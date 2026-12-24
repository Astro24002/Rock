<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, type ShallowRef } from 'vue'
import { ArrowLeft, RefreshCw } from '@lucide/vue'
import { ApiError, message } from '../../api/client'
import { useSession } from '../../app/session'
import { menuLabel, type ResourceKind, type ResourceMetadata } from './catalog'
import { tone, type Workload } from './workload'
import KubeValue from './KubeValue.vue'
import { useWorkspace } from './workspace'
import { highlight } from './manifest'
import ResourceBreadcrumb from './ResourceBreadcrumb.vue'
import { parents, scopeQuery } from './resourceTrail'
import WorkloadDetail from './WorkloadDetail.vue'
import ResourceTopology, { type Topology } from './ResourceTopology.vue'
import PodLogs from './PodLogs.vue'
import ConfigurationData from './ConfigurationData.vue'

const labels = {overview:'详情', events:'事件', logs:'日志', metrics:'指标', yaml:'YAML', topology:'拓扑'}
const tabNames = {overview:'Details', events:'Events', logs:'Logs', metrics:'Metrics', yaml:'YAML', topology:'Topology'}
type Action = keyof typeof labels
type Detail = {yaml:string} |
  {events:{type:string; reason:string; count:number; at:string}[]} |
  {metrics:{container:string; cpu:string; memory:string}[]; sampled_at:string}

const props = defineProps<{kind: ResourceKind; namespace: string; item: ResourceMetadata | Workload}>()
const session = useSession()
const { refresh } = useWorkspace()
const workload = computed(() => 'containers' in props.item ? props.item : undefined)
const containers = computed(() => workload.value?.containers || [])
const pod = computed(() => props.kind.path === 'pods')
const resourcePath = computed(() => '/resources/namespaces/' +
  [props.namespace, props.kind.path, props.item.name, props.item.uid].map(encodeURIComponent).join('/'))
const tabs = computed(() => {
  const actions: Action[] = ['overview']
  if (pod.value) actions.push('logs','events','metrics')
  else if (workload.value) actions.push('events')
  if (workload.value) actions.push('topology')
  actions.push('yaml')
  return actions
})
const active = ref<Action>('overview')
const container = ref('')

// Related Pods and the topology tab share a single UID-checked graph.
interface ReadState<T> { loading?: boolean; data?: T; error?: string }
const graph = shallowRef<ReadState<Topology>>()
const ancestors = computed(() => parents(props.item.uid, graph.value?.data?.nodes))
const diagnostic = shallowRef<ReadState<Detail>>()
const detail = computed(() => diagnostic.value?.data)
const yamlTokens = computed(() => detail.value && 'yaml' in detail.value ? highlight(detail.value.yaml,'YAML') : [])
const loading = computed(() => (active.value === 'topology' ? graph.value : diagnostic.value)?.loading)

async function read<T>(target: ShallowRef<ReadState<T> | undefined>, action: Exclude<Action, 'overview'|'logs'>) {
  const pending = {loading:true}
  target.value = pending
  const signal = session.signal
  const current = () => target.value === pending && !signal.aborted
  const path = resourcePath.value + '/' + action
  try {
    const data = await session.api<T>(path)
    if (current()) target.value = {data}
  } catch (cause) {
    if (!current()) return
    // A diagnostic can reveal a revoked grant or replaced UID while topology is still in flight.
    if (cause instanceof ApiError && [403,409].includes(cause.status)) graph.value = undefined
    const error = action === 'metrics' && cause instanceof ApiError && cause.status === 503
      ? '指标暂不可用。' : message(cause)
    target.value = {error}
  }
}

function loadTopology() {
  if (workload.value && !graph.value?.loading) read(graph, 'topology')
}

function select(action: Action, name?:string) {
  if (active.value === action) return
  diagnostic.value = undefined
  active.value = action
  container.value = ''
  if (action === 'logs') container.value = name || containers.value.find(c => !c.init)?.name || containers.value[0]?.name || ''
  if (action !== 'topology' || !graph.value) load()
}

function load() {
  const action = active.value
  if (action === 'overview' || !tabs.value.includes(action)) return
  if (action === 'topology') return loadTopology()
  if (action === 'logs') return
  read(diagnostic, action)
}

onMounted(() => {
  if (workload.value && (!pod.value || workload.value.owner_uid)) loadTopology()
  if (pod.value && history.state?.openLogs) {
    history.replaceState({...history.state, openLogs:false}, '')
    select('logs')
  }
})

onBeforeUnmount(() => {
  diagnostic.value = undefined
  graph.value = undefined
})
</script>

<template>
  <article class="workload-detail">
  <ResourceBreadcrumb :namespace="namespace" :kind="kind" :item="item" :ancestors="ancestors" :logs="active === 'logs'" />
  <header class="resource-title">
    <span class="resource-symbol"><component :is="kind.icon" :size="20" /></span>
    <h1>{{ item.name }}</h1>
    <span v-if="workload" class="resource-dot badge" :class="tone(workload.status)">
      <template v-if="!workload.phase || workload.phase !== workload.status">Rock · </template><KubeValue :value="workload.status" />
    </span>
    <span v-else-if="'terminating' in item && item.terminating" class="badge warning">Terminating（终止中）</span>
    <button class="button" aria-label="刷新资源详情" title="刷新资源详情" @click="refresh"><RefreshCw :size="15" /></button>
    <button class="button" @click="$router.push({query:{team:session.team?.team_id, namespace, kind:kind.path, ...scopeQuery(ancestors.at(-1))}})"><ArrowLeft :size="15" />返回 {{ menuLabel(kind) }}</button>
  </header>
  <p class="resource-subtitle"><span>{{ kind.label }} / {{ namespace }}</span><span>creationTimestamp<span class="resource-gloss">（创建时间）</span>{{ new Date(item.created).toLocaleString('zh-CN') }}</span></p>
  <div class="resource-tools">
    <div role="group" aria-label="资源详情">
      <button v-for="tab in tabs" :key="tab" :aria-label="labels[tab]" :aria-pressed="active === tab" @click="select(tab)">{{ tabNames[tab] }}<span v-if="tab !== 'yaml'" class="resource-gloss">（<span>{{ labels[tab] }}</span>）</span></button>
    </div>
    <button v-if="active !== 'overview' && active !== 'logs'" class="button" :disabled="loading"
      :title="'刷新' + labels[active]" :aria-label="'刷新' + labels[active]" @click="load"><RefreshCw :size="15" /></button>
  </div>
  <template v-if="active === 'overview'">
    <WorkloadDetail v-if="workload" :item="workload" :kind="kind" :namespace="namespace" :graph="graph?.data" :path="resourcePath"
      @logs="name => select('logs', name)" />
    <template v-else>
      <slot />
      <ConfigurationData v-if="kind.path==='configmaps' || kind.path==='secrets'" :path="resourcePath" :secret="kind.path==='secrets'" :name="item.name" />
    </template>
  </template>
  <ResourceTopology v-if="workload && (active === 'overview' || active === 'topology')" :uid="item.uid"
    :overview="active === 'overview'" :topology="graph?.data" :loading="graph?.loading" :error="graph?.error" @load="loadTopology" />
  <PodLogs v-else-if="active === 'logs' && container" :name="item.name" :containers="containers" :container="container"
    :path="resourcePath" @revoked="graph = undefined" />
  <div v-else-if="diagnostic?.error" role="alert" class="resource-state">{{ diagnostic.error }}<button class="button" @click="load">重试</button></div>
  <p v-else-if="loading" role="status">正在读取{{ labels[active] }}…</p>
  <p v-else-if="active === 'logs' && !container">暂无可选容器。</p>
  <template v-else-if="detail">
    <template v-if="'yaml' in detail">
      <strong v-if="kind.path==='secrets'">YAML（字段值已隐藏）</strong>
      <pre class="resource-output manifest-paint" tabindex="0"><span v-for="(part,i) in yamlTokens" :key="i" :class="part.style">{{ part.text }}</span></pre>
    </template>
    <template v-else-if="'events' in detail">
      <ul v-if="detail.events?.length" class="resource-events">
        <li v-for="(event, i) in detail.events" :key="i">
          <span class="badge" :class="{warning:event.type === 'Warning'}"><KubeValue :value="event.type" /></span>
          <strong><KubeValue :value="event.reason" /></strong><span>{{ event.count }} 次</span>
          <time v-if="event.at" :datetime="event.at" :title="event.at">{{ new Date(event.at).toLocaleString('zh-CN') }}</time>
        </li>
      </ul>
      <p v-else>暂无事件。</p>
    </template>
    <template v-else-if="'metrics' in detail && detail.metrics?.length">
      <time v-if="detail.sampled_at" :datetime="detail.sampled_at" :title="detail.sampled_at">timestamp（采样时间）{{ new Date(detail.sampled_at).toLocaleString('zh-CN') }}</time>
      <div class="resource-metrics">
        <strong>CONTAINER（容器）</strong><strong>CPU（处理器）</strong><strong>MEMORY（内存）</strong>
        <template v-for="m in detail.metrics" :key="m.container">
          <span>{{ m.container }}</span><span>{{ m.cpu || '暂无' }}</span><span>{{ m.memory || '暂无' }}</span>
        </template>
      </div>
    </template>
    <p v-else-if="active === 'metrics'">暂无指标数据。</p>
  </template>
  </article>
</template>
