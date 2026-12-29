<script setup lang="ts">
import { computed, onBeforeUnmount, provide, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronRight, LayoutDashboard, Plus, RefreshCw, Users, Workflow } from '@lucide/vue'
import { message } from '../api/client'
import { roleText, useSession } from '../app/session'
import { groups, kinds, menuLabel } from './resources/catalog'
import { restoreResourceView, workspaceKey, type ListState } from './resources/workspace'
import ResourceBreadcrumb from './resources/ResourceBreadcrumb.vue'
import { children, parents, readScope, topologyPath, type Controller, type ResourceRef } from './resources/resourceTrail'
import type { Topology } from './resources/ResourceTopology.vue'
import ResourceCreate from './resources/ResourceCreate.vue'
import NamespaceView from './resources/NamespaceView.vue'
import type { PanoramaNode } from './resources/panorama'

interface Snapshot<T = unknown> { items: T[]; observed_at: string }
interface Panorama extends Snapshot<PanoramaNode> { unavailable: string[] }
const views = [
  {path:'overview', label:'概览', icon:LayoutDashboard},
  {path:'panorama', label:'资源全景图', icon:Workflow},
]

defineEmits<{pick: [id:string]}>()
const session = useSession()
const route = useRoute()
const router = useRouter()
const focus = ref('')
const missing = ref(false)
const namespaces = ref<string[]>([])
const namespace = ref('')
const creating = computed(() => session.canCreateResources && route.query.create === '1')
const visibleGroups = computed(() => groups.map(group => ({...group, kinds:group.kinds.filter(kind => {
  if (kind.path === 'secrets') return session.canReadSecrets
  if (kind.path === 'configmaps') return session.canReadConfiguration
  return true
})})).filter(group => group.kinds.length))
const kind = shallowRef(groups[0].kinds[0])
const group = computed(() => groups.find(g => g.kinds.includes(kind.value))!)
const title = computed(() => group.value ? menuLabel(kind.value) : kind.value.label)
const example = computed(() => group.value && !['pods','events'].includes(kind.value.path))
const snapshot = shallowRef<Snapshot>()
const ancestors = shallowRef<Controller[]>([])
const panorama = shallowRef<Panorama>()
const observed = computed(() => panorama.value?.observed_at || snapshot.value?.observed_at)
const loading = ref<'namespaces' | 'items' | ''>('')
const error = ref('')
let revision = 0

function navigate(path: string, ns: string, uid?: string, logs = false) {
  if (!session.team) return
  const query = {team:session.team.team_id, namespace:ns, kind:path,
    ...(uid ? {[path === 'pods' ? 'pod_uid' : 'resource_uid']:uid} : {})}
  router.push({path:'/runtime/resources', query, state:{openLogs:logs}})
}

const lists = new Map<string,ListState>()
const detail = restoreResourceView(session.user!.id, session.team?.team_id || '', lists)
provide(workspaceKey, {lists, detail, navigate, refresh:() => load(true)})

// Persist navigation only. Never copy resource bodies, logs, editor drafts or preflight plans.
session.resourceView = () => {
  if (!namespace.value || error.value || loading.value) return {}
  const query:Record<string,string> = {namespace:namespace.value,kind:kind.value.path}
  if (!creating.value) {
    for (const name of ['resource_uid','pod_uid','owner_kind','owner_name','owner_uid']) {
      const value = route.query[name]
      if (typeof value === 'string') query[name] = value
    }
  }
  const state = lists.get(`${query.namespace}/${query.kind}/${query.owner_uid || ''}`)
  const list = state && {...state, scroll:focus.value ? state.scroll : window.scrollY}
  return {query, list, tab:focus.value === detail.uid ? detail.tab : undefined}
}

async function load(refreshGrants = false) {
  if (!session.team || route.path !== '/runtime/resources') return
  const {query} = route
  if (query.team !== undefined && query.team !== session.team.team_id) return
  // Session abort covers team changes; the revision also excludes slower requests within a team.
  const request = ++revision
  const signal = session.signal
  const current = () => request === revision && !signal.aborted
  error.value = ''
  focus.value = ''
  missing.value = false
  snapshot.value = undefined
  ancestors.value = []
  panorama.value = undefined
  loading.value = ''
  const selected = [...views, ...visibleGroups.value.flatMap(g => g.kinds)].find(k => k.path === (query.kind === undefined ? 'pods' : query.kind))
  const uid = query.pod_uid ?? query.resource_uid
  const invalid = !selected || (query.namespace !== undefined && (!query.namespace || typeof query.namespace !== 'string')) ||
    (query.pod_uid !== undefined && (selected.path !== 'pods' || !query.pod_uid)) ||
    (query.resource_uid !== undefined && ['pods','events','overview','panorama'].includes(selected.path)) ||
    (uid !== undefined && (!query.team || !query.namespace || !uid || typeof uid !== 'string'))
  kind.value = selected || kinds[0]
  try {
    if (refreshGrants || !namespaces.value.length) {
      loading.value = 'namespaces'
      const names = await session.api<string[]>('/resources/namespaces')
      if (!current()) return
      namespaces.value = names
    }
    const ns = query.namespace === undefined ? namespaces.value[0] : query.namespace
    namespace.value = typeof ns === 'string' && namespaces.value.includes(ns) ? ns : ''
    if (invalid || (ns !== undefined && !namespace.value)) {
      error.value = invalid ? '资源链接无效，请重新选择资源。' : '目标 Namespace 未授权，或不在当前集群。'
      return
    }
    const owner = readScope(query)
    if (!namespace.value || creating.value) return
    loading.value = 'items'
    const path = `/resources/namespaces/${encodeURIComponent(namespace.value)}/`
    if (views.some(view => view.path === kind.value.path)) {
      const result = await session.api<Panorama>(path + 'panorama')
      if (current()) panorama.value = result
      return
    }
    const [result, graph] = await Promise.all([
      session.api<Snapshot<ResourceRef>>(path + kind.value.path),
      owner && session.api<Topology>(topologyPath(namespace.value, owner)),
    ])
    if (!current()) return
    if (owner && graph) {
      const members = new Map(children(graph, owner, kind.value.path).map(n => [n.uid, n.owner_uid]))
      const items = result.items.filter(item => item.owner_uid && members.get(item.uid) === item.owner_uid)
      ancestors.value = [...parents(owner.uid, graph.nodes), owner]
      snapshot.value = {...result, items}
      return
    }
    if (typeof uid === 'string') {
      if (result.items.some(item => item.uid === uid)) focus.value = uid
      else missing.value = true
    }
    snapshot.value = result
  } catch (cause) {
    if (!current()) return
    if (loading.value === 'namespaces') {
      namespace.value = ''
      namespaces.value = []
    }
    error.value = message(cause)
  } finally {
    if (current()) loading.value = ''
  }
}

watch(() => route.fullPath, () => load(), {immediate:true})
onBeforeUnmount(() => { revision++; session.resourceView = undefined })
</script>

<template>
  <section data-page="/runtime/resources" class="content-section fill-workspace resource-workspace">
    <ResourceBreadcrumb v-if="!focus" :namespace="namespace" :kind="namespace && !error ? kind : undefined" :creating="creating" :ancestors="ancestors" />
    <div class="section-heading"><h1>资源管理</h1></div>
    <div class="work-surface resource-layout">
      <nav v-if="session.team" aria-label="资源类型" class="resource-nav">
        <div class="namespace-nav">
          <button v-for="v in views" :key="v.path" :aria-current="kind === v ? 'page' : undefined"
            :aria-label="v.label" :data-kind="v.path" :disabled="!namespace || loading === 'namespaces'" @click="navigate(v.path, namespace)">
            <component :is="v.icon" :size="16" aria-hidden="true" />{{ v.label }}
          </button>
        </div>
        <div v-for="g in visibleGroups" :key="g.name" role="group" :aria-label="g.name">
          <h2>{{ g.name }}</h2>
          <button v-for="k in g.kinds" :key="k.path" :aria-current="kind === k ? 'page' : undefined"
            :aria-label="menuLabel(k)" :title="menuLabel(k)" :data-kind="k.path"
            :disabled="!namespace || loading === 'namespaces'" @click="navigate(k.path, namespace)">
            <component :is="k.icon" :size="16" aria-hidden="true" />{{ k.label === 'PVC' ? 'PVC' : menuLabel(k) }}
          </button>
        </div>
      </nav>
      <div class="resource-content">
        <ResourceCreate v-if="creating && namespace && !error" :key="`${namespace}/${kind.path}`"
          :namespaces="namespaces" :namespace="namespace" :kind="kind" @locate="navigate" />
        <template v-else>
          <header v-if="!focus && session.team" class="resource-heading">
            <h2>{{ namespace ? title : 'Namespace' }} <small v-if="snapshot">{{ snapshot.items.length }}</small></h2>
            <label v-if="namespaces.length">Namespace
              <select :value="namespace" :disabled="loading === 'namespaces'" @change="navigate(kind.path, ($event.target as HTMLSelectElement).value)">
                <option v-if="!namespace" disabled value="">请选择 Namespace</option>
                <option v-for="name in namespaces" :key="name">{{ name }}</option>
              </select>
            </label>
            <time v-if="observed && (panorama || kind.path === 'events')" :datetime="observed" :title="observed">
              更新于 {{ new Date(observed).toLocaleTimeString('zh-CN') }}
            </time>
            <button class="button" title="刷新资源管理" aria-label="刷新资源管理" :disabled="!!loading" @click="load(true)"><RefreshCw :size="16" /></button>
            <RouterLink v-if="session.canCreateResources && namespace && example" class="button primary resource-add"
              :to="{query:{team:session.team.team_id, namespace, kind:kind.path, create:'1', example:'1'}}"><Plus :size="16" />新增 {{ kind.label }}</RouterLink>
            <button v-else-if="session.canCreateResources && namespace" class="button primary resource-add" :disabled="!!loading"
              @click="router.push({query:{team:session.team.team_id, namespace, kind:kind.path, create:'1'}})"><Plus :size="16" />新增资源</button>
          </header>
          <div v-if="!session.team" class="wb-chooser">
            <h2>{{ session.teams.length ? '选择团队' : '暂无可用团队' }}</h2>
            <button v-for="t in session.teams" :key="t.team_id" class="wb-choice" @click="$emit('pick', t.team_id)">
              <span class="wb-icon"><Users /></span>{{ t.name }}<small>{{ roleText(t) }}</small><span class="wb-icon"><ChevronRight /></span>
            </button>
          </div>
          <template v-else>
            <div v-if="error" class="resource-state" role="alert">
              <span>{{ error }}</span><button class="button primary" @click="load(true)">重试</button>
            </div>
            <p v-else-if="loading" class="resource-state" role="status">正在读取 {{ loading === 'namespaces' ? 'Namespace' : kind.label }}…</p>
            <div v-else-if="!namespace" class="resource-state resource-grants" role="status">
              <strong>当前团队暂无已授权的 Namespace。</strong>
              <span>请联系平台管理员，在「平台管理后台 → 命名空间」为当前团队分配 Namespace。</span>
              <span>团队 ID：<code>{{ session.team.team_id }}</code></span>
            </div>
            <p v-if="missing" role="status">未找到对应 UID 的 {{ kind.label }}，资源可能已删除或重建。</p>
            <NamespaceView v-if="panorama" :items="panorama.items" :unavailable="panorama.unavailable" :groups="visibleGroups"
              :map-view="kind.path === 'panorama'" @locate="(path, uid) => navigate(path, namespace, uid)" />
            <component :is="group.view" v-else-if="snapshot" :key="`${namespace}/${kind.path}`" :scope="ancestors.at(-1)"
              :kind="kind" :namespace="namespace" :focus="focus" :items="snapshot.items" :observed="observed" @locate="navigate" />
          </template>
        </template>
      </div>
    </div>
  </section>
</template>
