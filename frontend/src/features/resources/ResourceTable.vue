<script setup lang="ts" generic="T extends ResourceMetadata">
import { computed, onBeforeUnmount, onMounted, reactive, watch } from 'vue'
import { ChevronLeft, ChevronRight, ScrollText, Search } from '@lucide/vue'
import type { ResourceMetadata, ResourceViewProps } from './catalog'
import { age, useWorkspace } from './workspace'
import ResourceDetail from './ResourceDetail.vue'
import WideTable from './WideTable.vue'

const props = defineProps<ResourceViewProps<T> & {
  columns: string[]
  placeholder?: string
  matches?: (item:T, query:string) => boolean
  statusOf?: (item:T) => string
}>()
const { lists, navigate } = useWorkspace()
const key = `${props.namespace}/${props.kind.path}/${props.scope?.uid || ''}`
const pageSizes = [10,20,50,100]
const saved = lists.get(key)
const state = reactive({query:'', status:'', page:1, scroll:0, ...saved,
  pageSize:saved?.pageSize && pageSizes.includes(saved.pageSize) ? saved.pageSize : 20})
const selected = computed(() => props.items.find(item => item.uid === props.focus))
const counts = computed(() => {
  const totals = new Map([['', props.items.length]])
  if (props.statusOf) for (const item of props.items) {
    const label = props.statusOf(item)
    totals.set(label, (totals.get(label) || 0) + 1)
  }
  if (!totals.has(state.status)) totals.set(state.status, 0)
  return totals
})
const filtered = computed(() => {
  const q = state.query.trim().toLowerCase()
  return props.items.filter(item => (!state.status || props.statusOf?.(item) === state.status) &&
    (!q || item.wide?.some(cell=>cell.value.toLowerCase().includes(q)) || (props.matches ? props.matches(item, q) : item.name.toLowerCase().includes(q))))
})
const pages = computed(() => Math.max(1, Math.ceil(filtered.value.length/state.pageSize)))
const offset = computed(() => (state.page-1)*state.pageSize)
const rows = computed(() => filtered.value.slice(offset.value, offset.value+state.pageSize))
watch(() => [state.query, state.status, state.pageSize], () => { state.page = 1 })
watch(pages, n => { state.page = Math.min(state.page, n) }, {immediate:true})
onBeforeUnmount(() => {
  if (!selected.value) lists.set(key, {...state, scroll:window.scrollY})
})
onMounted(() => {
  if (!selected.value) lists.set(key, state)
  window.scrollTo({top:selected.value ? 0 : state.scroll, behavior:'instant'})
})
</script>

<template>
  <section class="workloads" :aria-label="kind.label">
    <ResourceDetail v-if="selected" :key="selected.uid" :kind="kind" :namespace="namespace" :item="selected">
      <slot name="detail" :item="selected" />
    </ResourceDetail>
    <template v-else>
      <header class="resource-filters">
        <div v-if="statusOf" class="resource-statuses" role="group" aria-label="状态筛选">
          <button v-for="[label,n] in counts" :key="label" :aria-pressed="state.status === label" @click="state.status = label">
            {{ label || '全部' }} <span>{{ n }}</span>
          </button>
        </div>
        <label><Search :size="15" aria-hidden="true" />
          <input v-model="state.query" type="search" aria-label="搜索资源" :placeholder="placeholder || '搜索资源名称'" autocomplete="off">
        </label>
      </header>
      <p v-if="!items.length" class="resource-state" role="status">{{ scope?.name || namespace }} 中暂无 {{ kind.label }}。</p>
      <div v-else-if="!filtered.length" class="resource-state" role="status">
        没有符合筛选条件的 {{ kind.label }}。<button class="button" @click="state.query = ''; state.status = ''">清除筛选</button>
      </div>
      <WideTable v-else-if="rows[0]?.wide" :kind="kind" :namespace="namespace" :rows="rows" />
      <table v-else :aria-label="kind.label + ' 列表'" :class="'list-' + kind.path">
        <thead><tr>
          <th>名称</th><th v-for="column in columns" :key="column">{{ column }}</th><th>存活时间</th><th v-if="kind.path === 'pods'">日志</th>
        </tr></thead>
        <tbody>
          <tr v-for="item in rows" :key="item.uid" class="workload-row">
            <td>
              <button :title="item.name" @click="navigate(kind.path, namespace, item.uid)">{{ item.name }}</button>
              <span v-if="item.terminating" class="badge warning">Terminating</span>
            </td>
            <slot name="cells" :item="item" />
            <td data-label="存活时间"><time :datetime="item.created" :title="new Date(item.created).toLocaleString('zh-CN')">{{ age(item.created, observed) }}</time></td>
            <td v-if="kind.path === 'pods'" data-label="日志">
              <button class="log-link" :aria-label="`查看 ${item.name} 日志`" title="查看日志" @click="navigate(kind.path, namespace, item.uid, true)"><ScrollText :size="15" /></button>
            </td>
          </tr>
        </tbody>
      </table>
      <footer class="resource-pager table-pager">
        <span aria-live="polite"><template v-if="rows.length">第 {{ offset+1 }}–{{ offset+rows.length }} 项，</template>共 {{ filtered.length }} 项</span>
        <label>每页<select v-model.number="state.pageSize" aria-label="每页条数"><option v-for="n in pageSizes" :key="n" :value="n">{{ n }}</option></select></label>
        <time v-if="observed" :datetime="observed" :title="observed">更新于 {{ new Date(observed).toLocaleTimeString('zh-CN') }}</time>
        <button :disabled="state.page <= 1" title="上一页" aria-label="上一页" @click="state.page--"><ChevronLeft :size="16" /></button>
        <b>{{ state.page }} / {{ pages }}</b>
        <button :disabled="state.page >= pages" title="下一页" aria-label="下一页" @click="state.page++"><ChevronRight :size="16" /></button>
      </footer>
    </template>
  </section>
</template>
