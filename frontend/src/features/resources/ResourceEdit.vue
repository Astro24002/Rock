<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { CheckCircle2, X } from '@lucide/vue'
import { fields, useResourceEdit } from './resourceEdit'
import { splitImage } from './workload'

defineProps<{kind:string;namespace:string;name:string}>()
defineEmits<{save:[]}>()
const edit=useResourceEdit()
const dialog=ref<HTMLDialogElement>()
const riskLabels:Record<string,string>={
  secret:'Secret 引用', pvc:'持久卷（PVC）', other_volume:'其他卷挂载',
  service_account_token:'可能挂载服务账号令牌', custom_service_account:'自定义服务账号',
  host_namespace:'共享宿主机命名空间', extra_privileges:'额外容器权限'
}
const podRisks=computed(()=>(edit.preview?.image_risks || []).filter(key=>key!=='image_source').map(key=>riskLabels[key] || key))
const rows=computed(()=>(edit.preview?.diffs||[]).flatMap(({section,before,after})=>{
  const target=edit.live?.sections?.find(s=>s.key===section)?.target
  return Object.keys(before).filter(key=>before[key]!==after[key]).map(key=>({section,target,key,before:before[key],after:after[key]}))
}))
const imageNotices=computed(()=>rows.value.filter(row=>row.key==='image' && (row.before.includes('@') || row.after.includes('@'))).map(row=>{
  const before=splitImage(row.before), after=splitImage(row.after)
  const target=row.target || row.section.slice(6)
  if (!after.IMAGE_DIGEST) return `${target}：已解除摘要锁定，将按标签 ${after.IMAGE_TAG || 'latest'} 拉取镜像。`
  if (before.IMAGE_DIGEST===after.IMAGE_DIGEST) return `${target}：镜像仍由摘要锁定，只修改标签不会切换镜像内容。`
  return `${target}：已指定新摘要，将按摘要拉取镜像。`
}))
function back() { if (!edit.busy) edit.preview=undefined }
onMounted(()=>dialog.value?.showModal())
onBeforeUnmount(()=>dialog.value?.close())
</script>

<template>
  <dialog ref="dialog" class="resource-edit" aria-label="确认变更" @cancel.prevent="back">
    <header><h2>确认变更</h2><code>{{ kind }} · {{ namespace }}/{{ name }}</code>
      <button class="button" aria-label="关闭" title="关闭" :disabled="edit.busy" @click="back"><X :size="16" /></button>
    </header>
    <p v-if="rows.some(r=>r.key==='replicas' && r.after==='0')" class="edit-warning">副本数为 0，所有实例都将停止。</p>
    <p v-for="notice in imageNotices" :key="notice" class="edit-warning">{{ notice }}</p>
    <p v-if="rows.some(r=>r.key==='port')" class="edit-warning">修改服务端口不会同步更新引用该端口的 Ingress 或其他客户端。</p>
    <div class="edit-compare" aria-label="配置双栏对比">
      <div><strong>Before（当前配置）</strong><strong>After（集群预检结果）</strong></div>
      <div v-for="row in rows" :key="row.section+':'+row.key" class="changed">
        <div v-for="side in (['before','after'] as const)" :key="side">
          <span>{{ row.target ? row.target+' · ' : '' }}{{ row.key }}（{{ fields[row.key] }}）</span>
          <code>{{ row[side] || '未设置' }}</code>
        </div>
      </div>
    </div>
    <div v-if="edit.preview?.image_identity_risk" class="edit-warning edit-overwrite">
      <strong>新镜像将沿用 Pod 配置，可能访问已有凭证和数据</strong>
      <span v-if="edit.preview.image_risks?.includes('image_source')">IMAGE_NAME 已变更，请确认新的镜像来源可信。</span>
      <span v-if="podRisks.length">Pod 预检：{{ podRisks.join('、') }}</span>
      <label><input v-model="edit.preview.imageConfirmed" type="checkbox" :disabled="edit.busy" />我已核对镜像版本并确认权限风险</label>
    </div>
    <div v-if="edit.preview?.managers?.length" class="edit-warning edit-overwrite">
      <strong>本次修改可能被覆盖</strong>
      <span>管理标记：{{ edit.preview.managers.map(m=>m==='ownerReferences'?'上级资源（ownerReferences）':m).join('、') }}</span>
      <span>升级、同步或自动调节可能改变这些字段。Rock 仅提交一次，不会自动改回。</span>
      <label><input v-model="edit.preview.acknowledged" type="checkbox" :disabled="edit.busy" />我已了解覆盖风险，仍要保存</label>
    </div>
    <footer>
      <span class="edit-ok"><CheckCircle2 :size="16" />预检通过 · {{ rows.length }} 项变更 · 5 min 内有效</span>
      <button class="button" :disabled="edit.busy" @click="back">返回修改</button>
      <button class="button primary" :disabled="edit.busy || !rows.length || !!edit.preview?.managers?.length && !edit.preview.acknowledged || edit.preview?.image_identity_risk && !edit.preview.imageConfirmed" @click="$emit('save')">{{ edit.busy?'保存中…':'确认保存' }}</button>
    </footer>
  </dialog>
</template>
