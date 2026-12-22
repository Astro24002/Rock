<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { RefreshCw, ShieldAlert } from '@lucide/vue'
import { useSession } from '../app/session'

const session = useSession()
const frame = ref<HTMLIFrameElement>()
const status = ref<'loading' | 'ready' | 'failed' | 'missing-token'>('loading')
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
    if (response.headers.get('X-Rock-Headlamp') === 'missing-token') {
      status.value = 'missing-token'
      return
    }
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
  if (session.user?.headlamp_unconfigured) return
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
  <section data-page="/runtime/headlamp" class="resources">
    <header>
      <h1>Headlamp（兼容模式）</h1>
      <template v-if="!session.user?.headlamp_unconfigured">
        <strong>集群：rock</strong>
        <button class="button" title="刷新资源管理" aria-label="刷新资源管理" :disabled="status === 'loading'" @click="connect"><RefreshCw :size="16" /></button>
      </template>
    </header>
    <div v-if="session.user?.headlamp_unconfigured || status === 'missing-token'" role="status">
      <ShieldAlert :size="20" aria-hidden="true" />未配置集群 Token，请联系平台管理员配置 Headlamp 凭证。
      <button v-if="status === 'missing-token'" class="button primary" @click="connect">重试</button>
    </div>
    <template v-else>
      <p><ShieldAlert :size="18" aria-hidden="true" />所有登录用户共享此 Token 的集群权限。若配置管理员 Token，所有用户均可读取 Secret 和修改集群资源。切换团队不会改变 Kubernetes 身份。</p>
      <iframe v-if="status === 'ready'" ref="frame" :src="source" title="Headlamp · rock 集群资源" referrerpolicy="no-referrer" @load="loaded"></iframe>
      <div v-else-if="status === 'failed'" role="alert">资源管理暂不可用。<button class="button primary" @click="connect">重试</button></div>
      <div v-else role="status">正在连接 Headlamp…</div>
    </template>
  </section>
</template>
