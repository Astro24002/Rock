<script setup lang="ts" generic="T extends ResourceMetadata">
import { computed, nextTick, ref, watch } from 'vue'
import { ChevronRight, Plus, Search } from '@lucide/vue'
import { useSession } from '../../app/session'
import type { ResourceMetadata, ResourceViewProps } from './catalog'
import ResourceDetail from './ResourceDetail.vue'

const props = defineProps<ResourceViewProps<T> & {
  columns: string[]
  placeholder?: string
  matches?: (item: T, query: string) => boolean
  statusOf?: (item: T) => string
}>()
const query = ref('')
const session = useSession()
const status = ref('')
const expanded = ref('')
const root = ref<HTMLElement>()
watch(() => props.focus, async uid => {
  if (!uid) return
  expanded.value = uid
  await nextTick()
  root.value?.querySelector('.workload-row.expanded')?.scrollIntoView({block:'center'})
}, {immediate:true})
const statuses = computed(() => {
  const values = new Set(props.statusOf ? props.items.map(props.statusOf) : [])
  if (status.value) values.add(status.value)
  return [...values].sort()
})
const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return props.items.filter(item => (!status.value || props.statusOf?.(item) === status.value) &&
    (!q || (props.matches ? props.matches(item, q) : item.name.toLowerCase().includes(q))))
})
watch(filtered, rows => {
  if (expanded.value && !rows.some(row => row.uid === expanded.value)) expanded.value = ''
})
</script>

<template>
  <section ref="root" class="workloads" :aria-label="kind.label">
    <header class="resource-filters">
      <h2>{{ kind.label }} <span class="count-badge">{{ filtered.length }}<template v-if="filtered.length !== items.length"> / {{ items.length }}</template></span></h2>
      <RouterLink v-if="session.canCreateResources && !['pods','replicasets'].includes(kind.path)" class="button resource-add"
        :to="{query:{team:session.team?.team_id, namespace, kind:kind.path, create:'1', example:'1'}}">
        <Plus :size="15" />新增 {{ kind.label }}
      </RouterLink>
      <label><Search :size="15" aria-hidden="true" />
        <input v-model="query" type="search" aria-label="搜索资源" :placeholder="placeholder || '搜索资源名称'" autocomplete="off">
      </label>
      <select v-if="statusOf" v-model="status" aria-label="状态筛选">
        <option value="">全部状态</option>
        <option v-for="s in statuses" :key="s">{{ s }}</option>
      </select>
    </header>
    <p v-if="!items.length" class="resource-state" role="status">{{ namespace }} 中暂无 {{ kind.label }}。</p>
    <div v-else-if="!filtered.length" class="resource-state" role="status">
      没有符合筛选条件的 {{ kind.label }}。<button class="button" @click="query = ''; status = ''">清除筛选</button>
    </div>
    <table v-else :aria-label="kind.label + ' 列表'">
      <thead><tr>
        <th>名称</th><th v-for="column in columns" :key="column">{{ column }}</th><th>创建时间</th>
      </tr></thead>
      <tbody v-for="item in filtered" :key="item.uid">
        <tr class="workload-row" :class="{expanded:expanded === item.uid}">
          <td>
            <button :aria-expanded="expanded === item.uid" @click="expanded = expanded === item.uid ? '' : item.uid">
              <ChevronRight :size="15" aria-hidden="true" />{{ item.name }}
            </button>
            <span v-if="item.terminating" class="badge warning">Terminating</span>
          </td>
          <slot name="cells" :item="item" />
          <td data-label="创建时间"><time :datetime="item.created" :title="item.created">{{ new Date(item.created).toLocaleString('zh-CN') }}</time></td>
        </tr>
        <tr v-if="expanded === item.uid">
          <td :colspan="columns.length + 2" class="workload-detail">
            <ResourceDetail :kind="kind" :namespace="namespace" :item="item">
              <slot name="detail" :item="item" />
            </ResourceDetail>
          </td>
        </tr>
      </tbody>
    </table>
  </section>
</template>
