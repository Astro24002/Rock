<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, shallowRef } from 'vue'
import { ChevronDown, ChevronUp, FileCode2, GitCompare, X } from '@lucide/vue'
import { compareYaml } from './historyDiff'
import { useSession } from '../../app/session'
import { message } from '../../api/client'

interface Edit {actor:string; at:string; resourceVersion:string; fields?:string[]; managers?:string[]}
interface Version {
  id:string
  observed_at:string
  resourceVersion:string
  manager?:string
  origin:'LIST'|'ADDED'|'MODIFIED'
  edit?:Edit
  diverged?:string[]
}
export interface HistoryData { versions:Version[]; deleted_at?:string; unobserved?:Edit[]; comparison_incomplete?:boolean }
const props = defineProps<{history:HistoryData; path:string; kind:string; name:string}>()
const session = useSession()
const names = {LIST:'基线 / 补采', ADDED:'新增', MODIFIED:'变更'}
const metadataOnly = ['pods','secrets'].includes(props.kind)
function fieldName(field:string) {
  const [section,key]=field.split('/')
  if (section==='replicas') return 'spec.replicas'
  if (section.startsWith('image:') || section.startsWith('resources:')) return section.split(':')[1]+ ' · '+key
  return section+' · '+key
}
const dialog = ref<HTMLDialogElement>()
const scroll = ref<HTMLElement>()
const selected = ref<Version>()
const baseline = ref<Version>()
const hunk = ref(0)
const error = ref('')
const yaml = ref('')
const changes = shallowRef<ReturnType<typeof compareYaml>>()
const timestamp = (value:string) => new Date(value).toLocaleString('zh-CN', {hour12:false,year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',fractionalSecondDigits:3})
let request = 0
function close() {
  request++
  dialog.value?.close()
  selected.value = baseline.value = undefined
  error.value = yaml.value = ''
  changes.value = undefined
}
function jump(index:number) {
  const view = scroll.value, diff = changes.value
  if (!view || !diff?.hunks.length) return
  hunk.value = index
  const row = view.children[diff.hunks[index]] as HTMLElement
  view.scrollTop = Math.max(0, row.offsetTop - view.clientHeight / 3)
}
async function inspect(current:Version, previous?:Version) {
  close()
  const serial = request
  const signal = session.signal
  selected.value = current
  baseline.value = previous
  hunk.value = 0
  dialog.value?.showModal()
  const load = (version:Version) => session.api<{yaml:string}>(`${props.path}/history?version=${version.id}`)
  try {
    const [to, from] = await Promise.all([load(current), previous && load(previous)])
    if (signal.aborted || request !== serial) return
    if (!from) { yaml.value = to.yaml; return }
    changes.value = compareYaml(from.yaml, to.yaml)
    if (!changes.value) error.value = '配置或差异过大，请分别查看两个版本的 YAML。'
    else if (changes.value.hunks.length) await nextTick(() => jump(0))
  } catch (cause) {
    if (!signal.aborted && request === serial) error.value = message(cause)
  }
}
onBeforeUnmount(close)
</script>

<template>
  <section aria-label="资源变更历史" class="resource-history">
    <p v-if="history.deleted_at">Deleted（已删除） {{ timestamp(history.deleted_at) }}</p>
    <p v-if="history.comparison_incomplete" class="history-note">部分历史快照无法读取，无法完整判断已提交字段的变化。</p>
    <p v-for="edit in history.unobserved" :key="edit.resourceVersion" class="history-note">
      {{ timestamp(edit.at) }} · Rock 提交 · {{ edit.actor }} · RV {{ edit.resourceVersion }} · 集群已接受，暂无对应快照
      <code v-if="edit.fields?.length">{{ edit.fields.map(fieldName).join('、') }}</code>
    </p>
    <p v-if="!history.versions.length && !history.unobserved?.length" class="resource-state">暂无保留的变更记录。</p>
    <template v-if="history.versions.length">
      <p v-if="metadataOnly" class="resource-gloss">{{ kind==='pods' ? 'Pod 仅记录生命周期。' : 'Secret 仅记录变更时间和资源版本，不保存字段内容。' }}</p>
      <table aria-label="历史版本">
        <thead><tr>
          <th>Observed<span class="resource-gloss">（采集时间）</span></th>
          <th>Type<span class="resource-gloss">（类型）</span></th>
          <th v-if="!metadataOnly">Source<span class="resource-gloss">（来源）</span></th>
          <th>resourceVersion</th><th v-if="!metadataOnly">操作</th>
        </tr></thead>
        <tbody><tr v-for="(v,i) in history.versions" :key="v.id" :class="{'container-selected':selected?.id===v.id}">
          <td><time :datetime="v.observed_at" :title="v.observed_at">{{ timestamp(v.observed_at) }}</time></td>
          <td class="history-kind">
            <span v-if="v.edit" class="history-user">Rock 提交</span>
            <span v-else-if="!v.diverged?.length">{{ names[v.origin] }}</span>
            <code v-if="v.edit?.fields?.length">{{ v.edit.fields.map(fieldName).join('、') }}</code>
            <template v-if="v.diverged?.length">
              <span class="history-diverged">与提交值不一致</span>
              <code>{{ v.diverged.map(fieldName).join('、') }}</code>
            </template>
          </td>
          <td v-if="!metadataOnly" class="history-source">
            <template v-if="v.edit"><strong>{{ v.edit.actor }}</strong><small v-if="v.edit.managers?.length">已确认覆盖风险 · {{ v.edit.managers.join('、') }}</small></template>
            <template v-else-if="v.manager">{{ v.manager }}<small>推测来源</small></template>
            <template v-else>未知</template>
          </td><td>{{ v.resourceVersion }}</td>
          <td v-if="!metadataOnly">
            <button class="text-link" :aria-label="'查看历史 YAML ' + timestamp(v.observed_at)" @click="inspect(v)"><FileCode2 :size="14"/> YAML</button>
            <button v-if="history.versions[i+1]" class="text-link" @click="inspect(v,history.versions[i+1])"><GitCompare :size="14"/> 对比上一条</button>
          </td>
        </tr></tbody>
      </table>
    </template>
    <dialog v-if="!metadataOnly" ref="dialog" class="history-dialog" :aria-label="baseline?'版本对比':'历史 YAML'" @cancel.prevent="close">
      <header>
        <h2>{{ baseline?'版本对比':'历史 YAML' }}</h2>
        <code :title="name">{{ name }}</code>
        <template v-if="changes?.hunks.length">
          <span class="diff-total"><b>−{{ changes.removed }}</b> <b>+{{ changes.added }}</b></span>
          <span aria-live="polite">{{ hunk+1 }} / {{ changes.hunks.length }} 处差异</span>
          <button class="button" title="上一处差异" aria-label="上一处差异" :disabled="!hunk" @click="jump(hunk-1)"><ChevronUp :size="16"/></button>
          <button class="button" title="下一处差异" aria-label="下一处差异" :disabled="hunk+1===changes.hunks.length" @click="jump(hunk+1)"><ChevronDown :size="16"/></button>
        </template>
        <button class="button" title="关闭预览" aria-label="关闭预览" @click="close"><X :size="16"/></button>
      </header>
      <div v-if="selected" class="history-headings">
        <div v-if="baseline"><strong>Before（旧版）</strong><time>{{ timestamp(baseline.observed_at) }}</time><code>RV {{ baseline.resourceVersion }}</code></div>
        <div><strong>{{ baseline?'After（新版）':'YAML' }}</strong><time>{{ timestamp(selected.observed_at) }}</time><code>RV {{ selected.resourceVersion }}</code></div>
      </div>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-else-if="changes && !changes.hunks.length" role="status">两个版本的配置相同。</p>
      <div v-else-if="changes" ref="scroll" class="history-diff" tabindex="0" aria-label="YAML 双栏对比">
        <div v-for="(row,i) in changes.rows" :key="i" class="diff-row" :class="{target:i===changes.hunks[hunk]}">
          <div :class="{removed:row.changed && row.left, gap:!row.left}">
            <template v-if="row.left"><span aria-hidden="true">{{ row.left.number }}</span><code>{{ row.left.text }}</code></template>
          </div>
          <div :class="{added:row.changed && row.right, gap:!row.right}">
            <template v-if="row.right"><span aria-hidden="true">{{ row.right.number }}</span><code>{{ row.right.text }}</code></template>
          </div>
        </div>
      </div>
      <pre v-else-if="yaml" class="resource-output" tabindex="0">{{ yaml }}</pre>
      <p v-else role="status">正在读取快照…</p>
    </dialog>
  </section>
</template>
