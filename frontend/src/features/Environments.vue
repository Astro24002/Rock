<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { RefreshCw } from '@lucide/vue'
import { ApiError, message } from '../api/client'
import { useSession } from '../app/session'
import ApprovalPolicy from './ApprovalPolicy.vue'

interface Environment {
  id:string; type_id?:string; name:string; note:string; status:string; version:number; access_level:string
}
interface EnvironmentType {id:string; name:string; slug:string; namespace:string; occupied:boolean}
interface Catalogue {environments:Environment[]; targets:{environment_id:string; namespace:string}[]}
const session = useSession()
const signal = session.signal
const catalogue = ref<Catalogue>()
const types = ref<EnvironmentType[]>([])
const dialog = ref<HTMLDialogElement>()
const deleting = ref<Environment>()
const policy = ref<Environment>()
const typeID = ref('')
const selected = computed(() => types.value.find(t => t.id === typeID.value && !t.occupied))
const note = ref('')
const confirmName = ref('')
const status = ref('')
const error = ref('')
const busy = ref(false)
const disabled = computed(() => busy.value || !catalogue.value || !session.admin || signal.aborted)
let disposed = false
let timer: ReturnType<typeof setTimeout>
onUnmounted(() => { disposed = true; clearTimeout(timer) })

async function load(notice = '') {
  clearTimeout(timer)
  if (!session.admin || signal.aborted || disposed) return
  busy.value = true
  try {
    const [data, choices] = await Promise.all([
      session.api<Catalogue>('/delivery'), session.api<{types:EnvironmentType[]}>('/environment-types'),
    ])
    if (disposed || signal.aborted) return
    catalogue.value = data
    types.value = choices.types
    status.value = notice
    if (data.environments.some(e => e.status === 'creating')) timer = setTimeout(() => load(), 5000)
  } catch (e) { catalogue.value = undefined; status.value = message(e) }
  finally { busy.value = false }
}
onMounted(() => load())

function open(env?:Environment) {
  if (disabled.value) return
  clearTimeout(timer)
  deleting.value = env
  note.value = confirmName.value = typeID.value = error.value = ''
  dialog.value?.showModal()
}
async function save() {
  if (disabled.value || !dialog.value?.open || disposed) return
  const env = deleting.value
  if (env ? confirmName.value !== env.name : !selected.value) return
  busy.value = true
  try {
    const result = await session.api<{status:string}>('/delivery/environments' + (env ? '/' + env.id : ''), env
      ? {method:'DELETE',body:{expected_version:env.version,confirm_name:confirmName.value}}
      : {method:'POST',body:{type_id:typeID.value,note:note.value.trim()}})
    dialog.value?.close()
    await load(env ? '环境已删除，Namespace 保留在平台资源回收站。' : result.status === 'active' ? '环境已创建。' : '已提交创建请求。')
  } catch (e) {
    if (e instanceof ApiError && e.status >= 400 && e.status < 500 && e.status !== 409) error.value = message(e)
    else {
      dialog.value?.close()
      await load(e instanceof ApiError && e.status === 409 ? message(e) : '提交结果待确认，请刷新核对。')
    }
  } finally { busy.value = false }
}
function closePolicy(notice?:string) {
  policy.value = undefined
  if (notice) load(notice)
}
</script>

<template>
  <section class="content-section" data-page="/team/environments">
    <div class="section-heading"><h1>环境列表</h1></div>
    <div class="work-surface">
      <div class="surface-toolbar">
        <p id="delivery-env-status" role="status">{{ status }}</p>
        <button class="button" title="刷新环境列表" aria-label="刷新环境列表" :disabled="busy" @click="load()"><RefreshCw :size="15" /></button>
        <button id="delivery-env-add" class="button primary" :disabled="disabled || !types.some(t => !t.occupied)" @click="open()">创建环境</button>
      </div>
      <div id="delivery-env-list" class="project-list">
        <p v-if="catalogue && !catalogue.environments.length" class="empty-content">{{ types.length ? '暂无环境' : '暂无可用环境类型，请联系平台管理员。' }}</p>
        <article v-for="env in catalogue?.environments" :key="env.id" class="project-row team-directory-entry">
          <div><strong>{{ types.find(t => t.id === env.type_id)?.name || env.name }}</strong>
            <p>Namespace · {{ catalogue?.targets.find(t => t.environment_id === env.id)?.namespace || env.name }}</p>
            <p v-if="env.note">{{ env.note }}</p>
          </div>
          <div v-if="env.status === 'active'" class="team-directory-actions">
            <button v-if="env.access_level === 'approval'" class="button" :disabled="disabled" @click="policy = env">审批授权</button>
            <button class="button" :disabled="disabled" @click="open(env)">删除</button>
          </div>
          <span v-else>{{ env.status === 'legacy' ? '历史环境 · 待核对' : env.status === 'creating' ? '创建中' : '创建异常，请联系平台管理员' }}</span>
        </article>
      </div>
    </div>
    <dialog ref="dialog" id="delivery-dialog" class="admin-dialog" aria-labelledby="delivery-title" @cancel="busy && $event.preventDefault()" @close="!busy && load()">
      <h2 id="delivery-title">{{ deleting ? '删除环境' : '创建环境' }}</h2>
      <form id="delivery-form" class="project-form" autocomplete="off" @submit.prevent="save">
        <template v-if="deleting">
          <p>团队将失去该环境的访问权限。Namespace 和其中的资源不会立即删除。</p>
          <label class="field">输入环境名称 {{ deleting.name }} 确认<input v-model="confirmName" required /></label>
        </template>
        <template v-else>
          <label class="field">环境类型<select v-model="typeID" required>
            <option disabled value="">选择环境类型</option>
            <option v-for="t in types" :key="t.id" :value="t.id" :disabled="t.occupied">{{ t.name }} · {{ t.slug }}{{ t.occupied ? '（已使用）' : '' }}</option>
          </select></label>
          <label class="field">Namespace<input :value="selected?.namespace" readonly placeholder="自动生成" /></label>
          <label class="field">备注（可选）<textarea v-model="note" rows="3" maxlength="500"></textarea></label>
        </template>
        <div id="delivery-error" role="alert">{{ error }}</div>
        <div class="dialog-actions"><button type="button" class="button" :disabled="busy" @click="dialog?.close()">取消</button>
          <button type="submit" class="button primary" :disabled="disabled || (deleting ? confirmName !== deleting.name : !selected)">{{ deleting ? '确认删除' : '创建环境' }}</button>
        </div>
      </form>
    </dialog>
    <ApprovalPolicy v-if="policy" :environment="policy" @close="closePolicy" />
  </section>
</template>
