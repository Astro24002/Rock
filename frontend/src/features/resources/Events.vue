<script setup lang="ts">
import { computed, ref } from 'vue'
import { Search } from '@lucide/vue'
import { kinds, type ResourceViewProps, type WideCell } from './catalog'
import WideTable from './WideTable.vue'
import { workloadKinds } from './workload'

interface ResourceEvent {
  uid: string
  wide?: WideCell[]
  at?: string
  type: 'Normal' | 'Warning' | 'Other'
  reason: string
  count: number
  object: {kind: string; name: string; uid: string}
}

const props = defineProps<ResourceViewProps<ResourceEvent>>()
defineEmits<{locate:[kind:string, namespace:string, uid:string]}>()
const query = ref('')
const type = ref('')
const targets = new Map([...workloadKinds, ...kinds].map(k => [k.path, k.label]))
const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return props.items.filter(e => (!type.value || type.value === e.type) &&
    ([e.reason, e.object.name, e.object.kind].some(s => s.toLowerCase().includes(q)) || e.wide?.some(c=>c.value.toLowerCase().includes(q))))
})
</script>

<template>
  <section class="workloads event-list" aria-label="Events">
    <header class="resource-filters">
      <h2>受支持资源事件 <span class="count-badge">{{ filtered.length }}</span></h2>
      <label><Search :size="15" aria-hidden="true" />
        <input v-model="query" type="search" aria-label="搜索事件" placeholder="搜索对象、原因、来源或消息" autocomplete="off">
      </label>
      <select v-model="type" aria-label="事件类型">
        <option value="">全部类型</option>
        <option>Warning</option><option>Normal</option><option>Other</option>
      </select>
    </header>
    <p v-if="!items.length" class="resource-state" role="status">{{ namespace }} 中暂无受支持资源事件。</p>
    <div v-else-if="!filtered.length" class="resource-state" role="status">
      没有符合筛选条件的事件。<button class="button" @click="query = ''; type = ''">清除筛选</button>
    </div>
    <WideTable v-else-if="filtered[0]?.wide" :kind="kind" :namespace="namespace" :rows="filtered">
      <template #object="{item:e,value}">
        <span v-if="e.object.kind==='replicasets'">{{ value }}</span>
        <button v-else :aria-label="e.object.name" @click="$emit('locate',e.object.kind,namespace,e.object.uid)">{{ value }}</button>
      </template>
    </WideTable>
    <div v-else class="event-scroll">
      <table aria-label="事件列表">
        <thead><tr><th>对象</th><th>类型</th><th>原因</th><th>次数</th><th>最近发生</th></tr></thead>
        <tbody>
          <tr v-for="e in filtered" :key="e.uid" class="workload-row">
            <td><small>{{ targets.get(e.object.kind) }}</small>
              <span v-if="e.object.kind === 'replicasets'">{{ e.object.name }}</span>
              <button v-else @click="$emit('locate', e.object.kind, namespace, e.object.uid)">{{ e.object.name }}</button>
            </td>
            <td><span class="badge" :class="{warning:e.type === 'Warning'}">{{ e.type }}</span></td>
            <td>{{ e.reason }}</td><td>{{ e.count }}</td>
            <td><time v-if="e.at" :datetime="e.at" :title="e.at">{{ new Date(e.at).toLocaleString('zh-CN') }}</time><span v-else>未知</span></td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>
