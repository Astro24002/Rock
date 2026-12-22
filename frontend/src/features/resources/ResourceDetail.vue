<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { RefreshCw } from '@lucide/vue'
import { ApiError, message } from '../../api/client'
import { roles, useSession } from '../../app/session'
import type { ResourceKind, ResourceMetadata } from './catalog'
import { workloadKinds, type Workload } from './workload'
import ResourceTopology, { type Topology } from './ResourceTopology.vue'

const labels = {overview:'概览', events:'事件', logs:'日志', metrics:'指标', yaml:'YAML', topology:'拓扑'}
type Action = keyof typeof labels
type Detail = {yaml:string} | {logs:string; truncated:boolean} | Topology |
  {events:{type:string; reason:string; count:number; at:string}[]} |
  {metrics:{container:string; cpu:string; memory:string}[]; sampled_at:string}

const props = defineProps<{kind: ResourceKind; namespace: string; item: ResourceMetadata | Workload}>()
const session = useSession()
const canReadLogs = computed(() => roles(session.team).some(role => role !== 'viewer'))
const containers = computed(() => 'containers' in props.item ? props.item.containers : [])
const tabs = computed(() => {
  const actions: Action[] = ['overview']
  const workload = workloadKinds.some(kind => kind.path === props.kind.path)
  if (workload) actions.push('events')
  if (props.kind.path === 'pods') {
    if (canReadLogs.value) actions.push('logs')
    actions.push('metrics')
  }
  actions.push('yaml')
  if (workload) actions.push('topology')
  return actions
})
const active = ref<Action>('overview')
const container = ref('')
const detail = shallowRef<Detail>()
const loading = ref(false)
const error = ref('')
let revision = 0

function select(action: Action) {
  if (active.value === action) return
  active.value = action
  container.value = ''
  if (action === 'logs') container.value = containers.value.find(c => !c.init)?.name || containers.value[0]?.name || ''
  load()
}

async function load() {
  // Only the current tool owns a response, including when a container changes mid-request.
  const request = ++revision
  const signal = session.signal
  const current = () => request === revision && !signal.aborted
  detail.value = undefined
  error.value = ''
  loading.value = false
  const action = active.value
  if (action === 'overview' || !tabs.value.includes(action)) return
  const path = [props.namespace, props.kind.path, props.item.name, props.item.uid, action]
  if (action === 'logs') {
    if (!container.value) return
    path.push(container.value)
  }
  loading.value = true
  try {
    const result = await session.api<Detail>('/resources/namespaces/' + path.map(encodeURIComponent).join('/'))
    if (current()) detail.value = result
  } catch (cause) {
    if (current()) error.value = action === 'metrics' && cause instanceof ApiError && cause.status === 503
      ? '指标暂不可用。' : message(cause)
  } finally {
    if (current()) loading.value = false
  }
}

watch(canReadLogs, allowed => {
  if (!allowed && active.value === 'logs') select('overview')
})
onBeforeUnmount(() => { revision++ })
</script>

<template>
  <div class="resource-tools">
    <div role="group" aria-label="资源详情">
      <button v-for="tab in tabs" :key="tab" :aria-pressed="active === tab" @click="select(tab)">{{ labels[tab] }}</button>
    </div>
    <label v-if="active === 'logs' && containers.length">容器
      <select v-model="container" aria-label="日志容器" @change="load">
        <option v-for="c in containers" :key="c.name" :value="c.name">{{ c.name }}{{ c.init ? '（初始化）' : '' }}</option>
      </select>
    </label>
    <button v-if="active !== 'overview' && (active !== 'logs' || container)" class="button" :disabled="loading"
      :title="'刷新' + labels[active]" :aria-label="'刷新' + labels[active]" @click="load"><RefreshCw :size="15" /></button>
  </div>
  <slot v-if="active === 'overview'" />
  <div v-else-if="error" role="alert" class="resource-state">{{ error }}<button class="button" @click="load">重试</button></div>
  <p v-else-if="loading" role="status">正在读取{{ labels[active] }}…</p>
  <p v-else-if="active === 'logs' && !container">暂无可选容器。</p>
  <template v-else-if="detail">
    <template v-if="'yaml' in detail">
      <strong>YAML 脱敏摘要</strong>
      <pre class="resource-output" tabindex="0">{{ detail.yaml || '暂无摘要。' }}</pre>
    </template>
    <template v-else-if="'logs' in detail">
      <span v-if="detail.truncated" class="badge warning">日志已截断</span>
      <pre v-if="detail.logs" class="resource-output" tabindex="0">{{ detail.logs }}</pre>
      <p v-else>暂无日志。</p>
    </template>
    <template v-else-if="'events' in detail">
      <ul v-if="detail.events?.length" class="resource-events">
        <li v-for="(event, i) in detail.events" :key="i">
          <span class="badge" :class="{warning:event.type === 'Warning'}">{{ event.type }}</span>
          <strong>{{ event.reason }}</strong><span>{{ event.count }} 次</span>
          <time v-if="event.at" :datetime="event.at" :title="event.at">{{ new Date(event.at).toLocaleString('zh-CN') }}</time>
        </li>
      </ul>
      <p v-else>暂无事件。</p>
    </template>
    <template v-else-if="'metrics' in detail && detail.metrics?.length">
      <time v-if="detail.sampled_at" :datetime="detail.sampled_at" :title="detail.sampled_at">采样时间 {{ new Date(detail.sampled_at).toLocaleString('zh-CN') }}</time>
      <div class="resource-metrics">
        <strong>容器</strong><strong>CPU</strong><strong>内存</strong>
        <template v-for="m in detail.metrics" :key="m.container">
          <span>{{ m.container }}</span><span>{{ m.cpu || '暂无' }}</span><span>{{ m.memory || '暂无' }}</span>
        </template>
      </div>
    </template>
    <p v-else-if="active === 'metrics'">暂无指标数据。</p>
    <ResourceTopology v-else-if="'nodes' in detail" :topology="detail" :uid="item.uid" />
  </template>
</template>
