<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ApiError, message } from '../api/client'
import { roles, useSession, type Membership } from '../app/session'

interface Member extends Membership {
  id:string; user_id:string; email:string; display_name:string; status:string; version:number
  effective_at?:string; expires_at?:string
}
interface Policy {
  version:number; publisher:string; publisher_membership:string; publisher_version:number
  reviewer:string; reviewer_membership:string; reviewer_version:number
}
const props = defineProps<{environment:{id:string; name:string}}>()
const emit = defineEmits<{close:[note?:string]}>()
const session = useSession()
const signal = session.signal
const path = `/delivery/environments/${encodeURIComponent(props.environment.id)}/approval-policy`
const dialog = ref<HTMLDialogElement>()
const managers = ref<Member[]>([])
const publisher = ref('')
const reviewer = ref('')
const policy = ref<Policy>()
const busy = ref(false)
const uncertain = ref(false)
const feedback = ref('正在读取授权…')
const enabled = computed(() => policy.value?.version && policy.value.publisher !== policy.value.reviewer)
const unchanged = computed(() => {
  const p = policy.value
  return p && publisher.value === p.publisher && reviewer.value === p.reviewer &&
    managers.value.some(m => m.id === p.publisher_membership && m.version === p.publisher_version) &&
    managers.value.some(m => m.id === p.reviewer_membership && m.version === p.reviewer_version)
})
const valid = computed(() => publisher.value && reviewer.value && publisher.value !== reviewer.value && !unchanged.value)
onMounted(async () => {
  dialog.value?.showModal()
  try {
    const [p, members] = await Promise.all([session.api<Policy>(path), session.api<Member[]>('/memberships')])
    policy.value = p
    managers.value = members.filter(m => roles(m).includes('release_manager') && m.status === 'active' &&
      (!m.expires_at || Date.parse(m.expires_at) > Date.now()) && (!m.effective_at || Date.parse(m.effective_at) <= Date.now()))
    if (managers.value.some(m => m.user_id === p.publisher && m.id === p.publisher_membership)) publisher.value = p.publisher
    if (managers.value.some(m => m.user_id === p.reviewer && m.id === p.reviewer_membership)) reviewer.value = p.reviewer
    feedback.value = enabled.value && !unchanged.value ? '成员角色已变更，请重新保存审批授权。'
      : managers.value.length < 2 ? '需要两名有效的发布负责人。' : !enabled.value ? '尚未启用授权。'
        : `授权 v${p.version} · 变更授权将使已有审批失效。`
  } catch (e) { feedback.value = message(e) }
})
async function update(disable = false) {
  if (!policy.value || !session.admin || signal.aborted || busy.value || uncertain.value) return
  if (disable ? !enabled.value || !confirm('停用授权并使此环境已有审批失效？') : !valid.value) return
  busy.value = true
  try {
    const action = disable ? {disable:true} : {publisher:publisher.value, reviewer:reviewer.value}
    await session.api(path, {method:'PUT', body:{...action, version:policy.value.version}})
    if (!signal.aborted) emit('close', disable ? '审批授权已停用。' : '审批授权已保存。')
  } catch (e) {
    uncertain.value = !(e instanceof ApiError) || !e.status || e.status >= 500
    feedback.value = uncertain.value ? '提交结果未知，请重新打开授权核对。' : message(e)
  } finally { busy.value = false }
}
</script>

<template>
  <dialog ref="dialog" id="policy-dialog" class="admin-dialog" aria-labelledby="policy-title" @cancel.prevent="!busy && emit('close')">
    <h2 id="policy-title">{{ environment.name }} · 审批授权</h2>
    <form id="policy-form" class="project-form" @submit.prevent="update()">
      <label class="field">发布人<select id="policy-publisher" v-model="publisher" required @change="publisher === reviewer && (reviewer = '')">
        <option value="">选择发布负责人</option>
        <option v-for="m in managers" :key="m.id" :value="m.user_id">{{ m.display_name }} · {{ m.email }}</option>
      </select></label>
      <label class="field">审批人<select id="policy-reviewer" v-model="reviewer" required>
        <option value="">选择发布负责人</option>
        <option v-for="m in managers" :key="m.id" :value="m.user_id" :disabled="m.user_id === publisher">{{ m.display_name }} · {{ m.email }}</option>
      </select></label>
      <div id="policy-feedback" role="status">{{ feedback }}</div>
      <div class="dialog-actions">
        <button v-if="enabled" id="policy-disable" type="button" class="button danger" :disabled="busy || uncertain" @click="update(true)">停用授权</button>
        <button id="policy-cancel" type="button" class="button" :disabled="busy" @click="emit('close')">取消</button>
        <button id="policy-save" type="submit" class="button primary" :disabled="busy || uncertain || !valid">保存授权</button>
      </div>
    </form>
  </dialog>
</template>
