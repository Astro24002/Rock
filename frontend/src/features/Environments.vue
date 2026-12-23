<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { RefreshCw } from '@lucide/vue'
import { ApiError, message } from '../api/client'
import { useSession } from '../app/session'
import ApprovalPolicy from './ApprovalPolicy.vue'

const stages = {unknown:'未指定', development:'开发', test:'测试', staging:'预发', production:'生产'}
const levels = {normal:'普通', protected:'受保护', approval:'审批'}
interface Environment {id: string; name: string; protection: keyof typeof stages; access_level: keyof typeof levels}
interface Catalogue {environments: Environment[]; targets: {environment_id:string}[]}
interface Grant {namespace:string; revision:string; environment_id?:string; logs:boolean; secret_metadata:boolean}
const grants = ref<Grant[]>([])
const selected = ref<Record<string,string>>({})
const grantStatus = ref('')
const session = useSession()
const signal = session.signal
const catalogue = ref<Catalogue>()
const dialog = ref<HTMLDialogElement>()
const editing = ref<Environment>()
const policy = ref<Environment>()
const name = ref('')
const stage = ref<Environment['protection']>('unknown')
const access = ref<Environment['access_level']>('normal')
const level = (env:Environment) => env.protection === 'production' ? 'approval' : env.access_level
const status = ref('')
const error = ref('')
const busy = ref(false)
const uncertain = ref(false)
const disabled = computed(() => busy.value || uncertain.value || !catalogue.value)
let disposed = false
onUnmounted(() => { disposed = true })

async function load(note = '') {
  if (!session.admin || signal.aborted || disposed) return
  busy.value = true
  status.value = '正在读取…'
  catalogue.value = undefined
  grants.value = []
  grantStatus.value = ''
  try {
    const data = await session.api<Catalogue>('/delivery')
    catalogue.value = {environments:data.environments || [], targets:data.targets || []}
    uncertain.value = false
    status.value = note
    try {
      grants.value = await session.api<Grant[]>('/namespace-grants')
      selected.value = Object.fromEntries(grants.value.map(g => [g.namespace, g.environment_id || '']))
    } catch (e) { grantStatus.value = message(e) }
  } catch (e) { status.value = message(e) }
  finally { busy.value = false }
}
onMounted(() => load())

async function bind(grant:Grant) {
  if (disabled.value || !session.admin || signal.aborted || disposed) return
  busy.value = true
  try {
    await session.api('/namespace-grants/' + encodeURIComponent(grant.namespace), {
      method:'PUT', body:{revision:grant.revision, environment_id:selected.value[grant.namespace] || null},
    })
    await load(`${grant.namespace} 的环境绑定已更新。`)
  } catch (e) { await load(message(e)) }
  finally { busy.value = false }
}

function edit(env?: Environment) {
  if (disabled.value) return
  editing.value = env
  name.value = env?.name || ''
  stage.value = env?.protection || 'unknown'
  access.value = env?.access_level || 'normal'
  error.value = ''
  dialog.value?.showModal()
}
async function write(method: 'POST'|'PUT'|'DELETE', id?: string, body?: object) {
  if (disabled.value || !session.admin || signal.aborted || disposed) return
  busy.value = true
  error.value = status.value = ''
  try {
    await session.api('/delivery/environments' + (id ? '/' + encodeURIComponent(id) : ''), {method, body})
    if (signal.aborted || disposed) return
    dialog.value?.close()
    await load(method === 'DELETE' ? '已删除。' : '已保存。')
  } catch (e) {
    uncertain.value = !(e instanceof ApiError) || !e.status || e.status >= 500
    if (uncertain.value) status.value = '提交结果未知，请刷新环境列表核对。'
    else if (!dialog.value?.open) status.value = message(e)
    error.value = status.value || message(e)
  } finally { busy.value = false }
}
function save() {
  if (!name.value.trim() || !dialog.value?.open) return
  write(editing.value ? 'PUT' : 'POST', editing.value?.id, {
    name:name.value.trim(), protection:stage.value, access_level:stage.value === 'production' ? 'approval' : access.value,
  })
}
function remove(env:Environment) {
  if (confirm(`删除「${env.name}」？`)) write('DELETE', env.id)
}
function closePolicy(note?:string) {
  policy.value = undefined
  if (note) load(note)
}
</script>

<template>
  <section class="content-section" data-page="/team/environments">
    <div class="section-heading"><h1>环境列表</h1>
      <div class="team-directory-actions">
        <button class="button" title="刷新环境列表" aria-label="刷新环境列表" :disabled="busy" @click="load()"><RefreshCw :size="15" /></button>
        <button id="delivery-env-add" class="button primary" :disabled="disabled" @click="edit()">创建环境</button>
      </div>
    </div>
    <div id="delivery-env-status" role="status">{{ status }}</div>
    <div id="delivery-env-list" class="project-list">
      <p v-if="catalogue && !catalogue.environments.length">暂无环境</p>
      <article v-for="env in catalogue?.environments" :key="env.id" class="project-row team-directory-entry">
        <div><strong>{{ env.name }}</strong><p>{{ stages[env.protection] || '未指定' }} · {{ levels[level(env)] || '权限未指定' }} · {{ catalogue?.targets.filter(t => t.environment_id === env.id).length }} 个部署项</p></div>
        <div class="team-directory-actions">
          <button class="button" :disabled="disabled" @click="edit(env)">编辑</button>
          <button v-if="level(env) === 'approval'" class="button" :disabled="disabled" @click="policy = env">{{ env.protection === 'production' ? '生产审批' : '审批授权' }}</button>
          <button class="button" :disabled="disabled || grants.some(g => g.environment_id === env.id)" :title="grants.some(g => g.environment_id === env.id) ? '请先解除命名空间绑定' : ''" @click="remove(env)">删除</button>
        </div>
      </article>
    </div>
    <div class="section-heading namespace-heading"><h2>命名空间绑定</h2></div>
    <div class="project-list" id="environment-grants">
      <p v-if="grantStatus" role="status">{{ grantStatus }}</p>
      <p v-else-if="catalogue && !busy && !grants.length">当前团队暂无已分配的 Namespace。</p>
      <article v-for="g in grants" :key="g.namespace" class="project-row team-directory-entry">
        <div><strong>{{ g.namespace }}</strong><p>Kubernetes · 资源只读{{ g.logs ? ' · Pod 日志' : '' }}{{ g.secret_metadata ? ' · Secret 元数据' : '' }}</p></div>
        <div class="team-directory-actions">
          <select v-model="selected[g.namespace]" :aria-label="`${g.namespace} 绑定环境`" :disabled="disabled">
            <option value="">未绑定环境</option>
            <option v-for="env in catalogue?.environments" :key="env.id" :value="env.id">{{ env.name }}</option>
          </select>
          <button class="button" :disabled="disabled || selected[g.namespace] === (g.environment_id || '')" @click="bind(g)">保存</button>
        </div>
      </article>
    </div>
    <dialog ref="dialog" id="delivery-dialog" class="admin-dialog" aria-labelledby="delivery-title" @cancel="busy && $event.preventDefault()">
      <h2 id="delivery-title">{{ editing ? '编辑' : '创建' }}环境</h2>
      <form id="delivery-form" class="project-form" autocomplete="off" @submit.prevent="save">
        <label class="field">名称<input id="delivery-name" v-model="name" required maxlength="80" list="delivery-env-examples" autofocus></label>
        <datalist id="delivery-env-examples"><option v-for="label in ['开发环境','测试环境','预发环境','生产环境']" :key="label" :value="label"></option></datalist>
        <label class="field">环境阶段<select id="delivery-protection" v-model="stage" :disabled="editing?.protection === 'production'">
          <option v-for="(text,key) in stages" :key="key" :value="key">{{ text }}</option>
        </select></label>
        <label class="field">访问级别<select id="delivery-access-level" :value="stage === 'production' ? 'approval' : access" :disabled="stage === 'production'"
          @change="access = ($event.target as HTMLSelectElement).value as Environment['access_level']">
          <option v-for="(text,key) in levels" :key="key" :value="key">{{ text }}</option>
        </select></label>
        <div id="delivery-error" role="alert">{{ error }}</div>
        <div class="dialog-actions"><button type="button" class="button" id="delivery-close" :disabled="busy" @click="dialog?.close()">取消</button>
          <button type="submit" class="button primary" :disabled="disabled || !name.trim()">保存</button></div>
      </form>
    </dialog>
    <ApprovalPolicy v-if="policy" :environment="policy" @close="closePolicy" />
  </section>
</template>
