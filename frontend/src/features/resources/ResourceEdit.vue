<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { CheckCircle2, X } from '@lucide/vue'
import { fields, useResourceEdit } from './resourceEdit'

defineProps<{kind:string;namespace:string;name:string}>()
defineEmits<{save:[]}>()
const edit=useResourceEdit()
const dialog=ref<HTMLDialogElement>()
const rows=computed(()=>(edit.preview?.diffs||[]).flatMap(({section,before,after})=>{
  const target=edit.live?.sections?.find(s=>s.key===section)?.target
  return Object.keys(before).filter(key=>before[key]!==after[key]).map(key=>({section,target,key,before:before[key],after:after[key]}))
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
    <p v-if="edit.live?.helm" class="edit-warning">此资源由 Helm 管理，下次升级可能覆盖本次变更。</p>
    <p v-if="rows.some(r=>r.key==='replicas' && r.after==='0')" class="edit-warning">副本数为 0，所有实例都将停止。</p>
    <p v-if="rows.some(r=>r.key==='image' && r.after.includes('@') && r.before.split('@')[1]===r.after.split('@')[1])" class="edit-warning">镜像仍由摘要锁定，只修改标签不会切换镜像内容。</p>
    <p v-if="rows.some(r=>r.key==='image' && r.before.includes('@') && !r.after.includes('@'))" class="edit-warning">已解除摘要锁定，将按标签拉取镜像。未填标签时使用 latest。</p>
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
    <footer>
      <span class="edit-ok"><CheckCircle2 :size="16" />预检通过 · {{ rows.length }} 项变更 · 5 min 内有效</span>
      <button class="button" :disabled="edit.busy" @click="back">返回修改</button>
      <button class="button primary" :disabled="edit.busy || !rows.length" @click="$emit('save')">{{ edit.busy?'保存中…':'确认保存' }}</button>
    </footer>
  </dialog>
</template>
