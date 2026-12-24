<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { ArrowLeft, CheckCircle2, FileUp, ListChecks, Plus, WrapText } from '@lucide/vue'
import { message } from '../../api/client'
import { useSession } from '../../app/session'
import type { ResourceKind } from './catalog'
import { canEdit, display, example, formKinds, highlight, limit, parse, type Format, type Manifest } from './manifest'
import ManifestForm from './ManifestForm.vue'

interface Result { plan_id?:string; items:{status:string; collection:string; uid?:string; message?:string}[] }
const labels: Record<string,string> = {checked:'预检查通过',created:'已创建',failed:'失败',unknown:'待核对',skipped:'未执行'}
const props = defineProps<{namespaces:string[]; namespace:string; kind:ResourceKind}>()
defineEmits<{locate:[path:string, namespace:string, uid?:string]}>()
const session = useSession()
const target = ref(props.namespace)
const format = ref<Format | 'Form'>('Form')
const initial = () => example(formKinds.includes(props.kind.label) || props.kind.label === 'PVC' ? props.kind.label : 'Deployment')
const forms = ref<Manifest[]>([initial()])
const selected = ref(0)
const fieldset = ref<HTMLFieldSetElement>()
const source = ref('')
const editor = ref<HTMLTextAreaElement>()
const painted = ref<HTMLElement>()
const gutter = ref<HTMLElement>()
const file = ref<HTMLInputElement>()
const result = shallowRef<Result>()
const busy = ref('')
const feedback = ref('')
const parsed = computed(() => format.value === 'Form'
  ? {items:forms.value, error:new Blob([JSON.stringify(forms.value)]).size > limit ? '清单不能超过 256 KiB。' : ''}
  : parse(source.value,format.value))
const tokens = computed(() => format.value === 'Form' ? [] : highlight(source.value,format.value))
const lineNumbers = computed(() => source.value.split('\n').map((_,i)=>i+1).join('\n'))
const validation = computed(() => {
  if (parsed.value.error) return parsed.value.error
  for (const [i,item] of parsed.value.items.entries()) {
    if (![item?.kind,item?.apiVersion,item?.metadata?.name].every(v => typeof v === 'string' && v))
      return `资源 ${i+1} 缺少有效的 apiVersion、kind 或 metadata.name。`
    if (item.metadata.namespace !== undefined && item.metadata.namespace !== target.value)
      return `资源 ${i+1} 的命名空间与所选 Namespace 不一致。`
    if (item.kind === 'Service' && item.metadata.name.includes('.')) return `资源 ${i+1} 的 Service 名称不能包含点号。`
    if (item.kind === 'Ingress' && Array.isArray(item.spec?.rules)) {
      for (const rule of item.spec.rules) {
        if (!Array.isArray(rule?.http?.paths)) continue
        for (const path of rule.http.paths) {
          if (path?.backend?.resource) continue
          const service = path?.backend?.service
          if (typeof service?.name === 'string' && service.name.includes('.')) return `资源 ${i+1} 的后端服务名称不能包含点号，请填写当前 Namespace 内的 Service 名称。`
        }
      }
    }
  }
  return ''
})
const hasWorkload = computed(() => parsed.value.items.some(i => ['Deployment','StatefulSet','DaemonSet','Job','CronJob'].includes(i?.kind)))
const created = computed(() => result.value?.items.some(r => ['created','unknown'].includes(r.status)))
const approved = computed(() => {
  const check = result.value
  return check?.plan_id && !validation.value && check.items.length === parsed.value.items.length &&
    check.items.every(item => item.status === 'checked') ? check.plan_id : undefined
})
let expiry: ReturnType<typeof setTimeout> | undefined
let version = 0
let dirty = false
let active = true
onBeforeUnmount(() => { active = false; clearTimeout(expiry) })
function invalidate() {
  version++
  clearTimeout(expiry)
  result.value = undefined
  feedback.value = ''
}
watch([source,target,format], () => { invalidate(); nextTick(sync) }, {flush:'sync'})
watch(forms, () => { dirty = true; invalidate() }, {deep:true,flush:'sync'})

function changeKind(kind:string) {
  if (dirty && !confirm('切换资源类型将替换当前资源的配置，是否继续？')) return
  forms.value[selected.value] = example(kind)
  dirty = forms.value.length > 1
}

function sync() {
  if (!editor.value || !painted.value || !gutter.value) return
  painted.value.scrollTop = gutter.value.scrollTop = editor.value.scrollTop
  painted.value.scrollLeft = editor.value.scrollLeft
}
function indent(event: KeyboardEvent) {
  if (event.shiftKey || busy.value || !editor.value) return
  event.preventDefault()
  const field = editor.value
  field.setRangeText('  ',field.selectionStart,field.selectionEnd,'end')
  source.value = field.value
}
function convert(next: Format | 'Form') {
  if (busy.value) return
  const items = parsed.value.items
  if (next === 'Form') {
    if (parsed.value.error) return
    if (!items.every(canEdit)) {
      feedback.value = '部分资源不支持表单编辑，请在清单中检查资源类型和字段结构。'
      return
    }
    forms.value = items.length ? items : [initial()]
    dirty = !!items.length
    source.value = ''
    selected.value = 0
  } else if (items.length) source.value = display(items,next)
  format.value = next
}
async function upload() {
  const input = file.value, selected = input?.files?.[0]
  if (!input || !selected || busy.value) return
  input.value = ''
  invalidate()
  if (selected.size > limit) { feedback.value = '文件不能超过 256 KiB。'; return }
  busy.value = '导入中'
  try {
    const text = await selected.text()
    source.value = text.replace(/^\uFEFF/,'').replace(/\r\n?/g,'\n')
    format.value = /\.json$/i.test(selected.name) ? 'JSON' : 'YAML'
    feedback.value = ''
  } catch { feedback.value = '无法读取文件。' } finally { busy.value = '' }
}
async function submit(dry:boolean) {
  const documents = parsed.value.items, plan = approved.value
  if (busy.value || validation.value || !documents.length || created.value || (!dry && !plan)) return
  const invalid = fieldset.value?.querySelector<HTMLInputElement>('input:invalid,select:invalid,textarea:invalid')
  if (invalid) {
    const section = invalid.closest('details')
    if (section) section.open = true
    invalid.reportValidity()
    return
  }
  invalidate()
  const submitted = version, started = Date.now()
  const signal = session.signal
  const action = dry ? 'preflight' : 'create'
  busy.value = dry ? '预检查中' : '创建中'
  try {
    const data = await session.api<Result>(`/resources/namespaces/${encodeURIComponent(target.value)}/${action}`, {
      method:'POST',body:{documents,...(dry ? {} : {plan_id:plan})},
    })
    if (!active || signal.aborted || submitted !== version) return
    result.value = data
    if (approved.value) expiry = setTimeout(() => {
      invalidate()
      feedback.value = '预检查已过期，请重新预检查。'
    }, started + 300000 - Date.now())
  } catch (err) {
    if (!active || signal.aborted || submitted !== version) return
    feedback.value = message(err)
  } finally { busy.value = '' }
}
</script>

<template>
  <section class="resource-create" aria-label="新增资源">
    <header class="resource-heading">
      <button class="button" title="返回资源列表" aria-label="返回资源列表" :disabled="!!busy" @click="$emit('locate',kind.path,namespace)"><ArrowLeft :size="16" /></button>
      <h1>新增资源</h1>
      <label>Namespace<select v-model="target" :disabled="!!busy"><option v-for="n in namespaces" :key="n">{{ n }}</option></select></label>
    </header>
    <div class="manifest-grid">
      <div class="manifest-source">
        <div class="manifest-toolbar">
          <div class="manifest-modes" role="group" aria-label="清单格式">
            <button v-for="mode in (['Form','YAML','JSON'] as const)" :key="mode" :aria-pressed="mode === format" :disabled="!!busy || (mode === 'Form' && !!parsed.error)"
              @click="mode !== format && convert(mode)">{{ mode }}</button>
          </div>
          <input ref="file" hidden type="file" accept=".yaml,.yml,.json" aria-label="资源文件" @change="upload">
          <button class="button quiet" :disabled="!!busy" @click="file?.click()"><FileUp :size="15" />导入文件</button>
          <button v-if="format !== 'Form'" class="button quiet" :disabled="!!busy || !!parsed.error || !parsed.items.length" @click="convert(format)"><WrapText :size="15" />格式化</button>
        </div>
        <fieldset v-if="format === 'Form'" ref="fieldset" class="manifest-form" :disabled="!!busy" @input="invalidate">
          <label v-if="forms.length > 1" class="mf-batch" @input.stop>当前资源
            <select v-model="selected"><option v-for="(item,i) in forms" :key="i" :value="i">{{ i+1 }} · {{ item.kind }} / {{ item.metadata.name }}</option></select>
          </label>
          <ManifestForm :key="`${selected}/${forms[selected].kind}`" :doc="forms[selected]" :namespace="target" @change-kind="changeKind" />
        </fieldset>
        <div v-else class="manifest-editor">
          <pre ref="gutter" aria-hidden="true">{{ lineNumbers }}</pre>
          <pre ref="painted" class="manifest-paint" aria-hidden="true"><span v-for="(part,i) in tokens" :key="i" :class="part.style">{{ part.text }}</span></pre>
          <textarea ref="editor" v-model="source" aria-label="资源清单" :readonly="!!busy" :maxlength="limit" autocomplete="off" autocapitalize="off"
            spellcheck="false" wrap="off" :placeholder="`输入 ${format} 资源清单`" @scroll="sync" @keydown.tab="indent"></textarea>
        </div>
      </div>
      <aside class="manifest-preview" aria-live="polite">
        <h2>资源预览 <span class="count-badge">{{ parsed.items.length }}</span></h2>
        <p v-if="validation || feedback" class="manifest-error" role="alert">{{ validation || feedback }}</p>
        <p v-else-if="!parsed.items.length">暂无资源</p>
        <template v-if="!validation">
          <article v-for="(item,i) in parsed.items" :key="i">
            <small>{{ item.kind }} · {{ item.apiVersion }}</small>
            <strong>{{ item.metadata.name }}</strong>
            <p>Namespace · {{ target }}</p>
            <p v-if="typeof item.spec?.replicas === 'number'">副本数 · {{ item.spec.replicas }}</p>
            <template v-if="result?.items[i]">
              <span class="badge" :class="['created','checked'].includes(result.items[i].status) ? 'success' : 'warning'">{{ labels[result.items[i].status] }}</span>
              <button v-if="result.items[i].uid" class="button quiet" @click="$emit('locate',result.items[i].collection,target,result.items[i].uid)">查看资源</button>
              <p v-if="result.items[i].message" class="manifest-error">{{ result.items[i].message }}</p>
            </template>
          </article>
          <p v-if="hasWorkload">容器安全策略：不挂载 SA 令牌，禁止提权，移除全部 Linux capabilities。</p>
        </template>
      </aside>
    </div>
    <footer class="manifest-actions">
      <span role="status">{{ busy || (approved ? '预检查通过，5m 内有效' : '') }}</span>
      <button class="button" :disabled="!!busy" @click="$emit('locate',kind.path,target)">{{ created ? '返回列表' : '取消' }}</button>
      <button class="button" :disabled="!!busy || !!validation || !parsed.items.length || created" @click="submit(true)"><ListChecks :size="16" />预检查</button>
      <button class="button primary" :disabled="!!busy || !approved" @click="submit(false)"><component :is="approved ? CheckCircle2 : Plus" :size="16" />创建资源</button>
    </footer>
  </section>
</template>
