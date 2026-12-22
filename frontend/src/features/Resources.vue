<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { RefreshCw, ShieldAlert } from '@lucide/vue'
import { useSession } from '../app/session'

const session = useSession()
const frame = ref<HTMLIFrameElement>()
const status = ref<'loading' | 'ready' | 'failed'>('loading')
const root = '/headlamp/'
const scope = new AbortController()
let timer: number

// Only restore cluster UI paths. Never carry queries, fragments or proxy API URLs.
function resourcePath(path: unknown) {
  return typeof path === 'string' && path.length <= 1024 &&
    /^\/headlamp\/c\/rock(?:\/[A-Za-z0-9][A-Za-z0-9._-]*)*\/?$/.test(path) ? path : root
}
let source = resourcePath(history.state?.headlamp)

function remember() {
  const current = frame.value?.contentDocument?.location
  if (!current || current.origin !== location.origin) return
  const path = resourcePath(current.pathname)
  if (path === source) return
  source = path
  history.replaceState({...history.state, headlamp:path}, '')
}

async function connect() {
  remember()
  status.value = 'loading'
  try {
    const signal = AbortSignal.any([scope.signal, session.signal, AbortSignal.timeout(10000)])
    const response = await fetch(root, {cache:'no-store', mode:'same-origin', redirect:'error', signal})
    if (response.status === 401) return session.login(true)
    status.value = response.status === 200 ? 'ready' : 'failed'
  } catch { status.value = 'failed' }
}

function loaded() {
  const doc = frame.value?.contentDocument
  const entry = doc?.defaultView?.performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming | undefined
  if (entry?.responseStatus === 401) return session.login(true)
  if (!doc || !doc.location.pathname.startsWith(root) || (entry && entry.responseStatus >= 400)) {
    status.value = 'failed'
    return
  }
  remember()
}

onMounted(() => {
  connect()
  // SPA pushState doesn't fire load or popstate. Also capture immediate reloads.
  timer = window.setInterval(remember, 500)
  window.addEventListener('beforeunload', remember)
})
onBeforeUnmount(() => {
  scope.abort()
  window.clearInterval(timer)
  window.removeEventListener('beforeunload', remember)
})
</script>

<template>
  <section data-page="/runtime/resources" class="resources">
    <header>
      <h1>资源管理</h1><strong>集群：rock</strong>
      <button class="button" title="刷新资源管理" aria-label="刷新资源管理" :disabled="status === 'loading'" @click="connect"><RefreshCw :size="16" /></button>
    </header>
    <p><ShieldAlert :size="18" aria-hidden="true" />共享管理员权限：所有登录用户均可读取 Secret 和修改整个集群的资源。切换团队不会改变 Kubernetes 身份。</p>
    <iframe v-if="status === 'ready'" ref="frame" :src="source" title="Headlamp · rock 集群资源" referrerpolicy="no-referrer" @load="loaded"></iframe>
    <div v-else-if="status === 'failed'" role="alert">资源管理暂不可用。<button class="button primary" @click="connect">重试</button></div>
    <div v-else role="status">正在连接 Headlamp…</div>
  </section>
</template>
