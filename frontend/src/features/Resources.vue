<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { useRoute } from 'vue-router'
import { ChevronRight, RefreshCw, Users } from '@lucide/vue'
import { message } from '../api/client'
import { roleText, useSession } from '../app/session'
import { groups } from './resources/catalog'

interface Snapshot { items: unknown[]; observed_at: string }

defineEmits<{pick: [id:string]}>()
const session = useSession()
const {query} = useRoute()
const linked = query.team === session.team?.team_id && typeof query.pod_uid === 'string' && typeof query.namespace === 'string'
  ? {uid:query.pod_uid, namespace:query.namespace} : undefined
const focus = ref('')
const missing = ref(false)
const namespaces = ref<string[]>([])
const namespace = ref('')
const kind = shallowRef(groups[0].kinds[0])
const group = computed(() => groups.find(g => g.kinds.includes(kind.value))!)
const snapshot = shallowRef<Snapshot>()
const loading = ref<'namespaces' | 'items' | ''>('')
const error = ref('')
let revision = 0

async function load(refreshGrants = false, locate = false) {
  if (!session.team) return
  // Session abort covers team changes; the revision also excludes slower requests within a team.
  const request = ++revision
  const signal = session.signal
  const current = () => request === revision && !signal.aborted
  error.value = ''
  focus.value = ''
  missing.value = false
  snapshot.value = undefined
  try {
    if (refreshGrants) {
      loading.value = 'namespaces'
      const names = await session.api<string[]>('/resources/namespaces')
      if (!current()) return
      namespaces.value = names
      if (locate && linked) {
        if (!names.includes(linked.namespace)) {
          error.value = '目标 Namespace 未授权，或不在当前集群。'
          return
        }
        namespace.value = linked.namespace
      }
      if (!names.includes(namespace.value)) namespace.value = names[0] || ''
    }
    if (!namespace.value) return
    loading.value = 'items'
    const path = `/resources/namespaces/${encodeURIComponent(namespace.value)}/${kind.value.path}`
    const result = await session.api<Snapshot>(path)
    if (!current()) return
    if (locate && linked) {
      if (result.items.some(item => (item as {uid:string}).uid === linked.uid)) focus.value = linked.uid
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

onMounted(() => load(true, true))
onBeforeUnmount(() => { revision++ })
</script>

<template>
  <section data-page="/runtime/resources" class="resource-workspace wide-page">
    <header class="resource-heading">
      <h1>资源管理</h1>
      <template v-if="session.team">
        <label v-if="namespaces.length">Namespace
          <select v-model="namespace" :disabled="loading === 'namespaces'" @change="load()">
            <option v-for="name in namespaces" :key="name">{{ name }}</option>
          </select>
        </label>
        <time v-if="snapshot?.observed_at" :datetime="snapshot.observed_at" :title="snapshot.observed_at">
          更新于 {{ new Date(snapshot.observed_at).toLocaleTimeString('zh-CN') }}
        </time>
        <button class="button" title="刷新资源管理" aria-label="刷新资源管理" :disabled="!!loading" @click="load(true)"><RefreshCw :size="16" /></button>
      </template>
    </header>
    <div v-if="!session.team" class="wb-chooser">
      <h2>{{ session.teams.length ? '选择团队' : '暂无可用团队' }}</h2>
      <button v-for="t in session.teams" :key="t.team_id" class="wb-choice" @click="$emit('pick', t.team_id)">
        <span class="wb-icon"><Users /></span>{{ t.name }}<small>{{ roleText(t) }}</small><span class="wb-icon"><ChevronRight /></span>
      </button>
    </div>
    <template v-else>
      <nav v-if="namespace" aria-label="资源类型" class="resource-nav">
        <div v-for="g in groups" :key="g.name" role="group" :aria-label="g.name">
          <h2>{{ g.name }}</h2>
          <button v-for="k in g.kinds" :key="k.path" :aria-current="kind === k ? 'page' : undefined"
            :disabled="loading === 'namespaces'" @click="kind = k; load()">
            <component :is="k.icon" :size="16" aria-hidden="true" />{{ k.label }}
          </button>
        </div>
      </nav>
      <div v-if="error" class="resource-state" role="alert">
        <span>{{ error }}</span><button class="button primary" @click="load(true)">重试</button>
      </div>
      <p v-else-if="loading" class="resource-state" role="status">正在读取 {{ loading === 'namespaces' ? 'Namespace' : kind.label }}…</p>
      <div v-else-if="!namespace" class="resource-state resource-grants" role="status">
        <strong>当前团队暂无已授权的 Namespace。</strong>
        <span>请联系集群管理员，在 Rock 的 resourcePolicyConfigMap 中绑定团队与 Namespace，并配置只读 RBAC。</span>
        <span>团队 ID：<code>{{ session.team.team_id }}</code></span>
      </div>
      <p v-if="missing" role="status">未找到对应 UID 的 Pod，实例可能已重建。</p>
      <component :is="group.view" v-if="namespace && !error" v-show="snapshot" :key="`${namespace}/${kind.path}`"
        :kind="kind" :namespace="namespace" :focus="focus" :items="snapshot?.items || []" />
    </template>
  </section>
</template>
