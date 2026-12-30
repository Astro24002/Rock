<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Activity, ArrowLeft, Box, Building2, ChevronDown, ChevronRight, Clock3, Cloud, CodeXml, Database,
  FolderGit2, HeartPulse, KeyRound, Layers, LayoutDashboard, LayoutGrid, Link2, Menu, Monitor, Package,
  PanelLeftClose, PanelLeftOpen,
  Rocket, Search, Server, Settings2, ShieldCheck, Terminal, UserRound, Users, Workflow, X,
} from '@lucide/vue'
import { request, message } from '../api/client'
import pages from '../routes.json'
import { useSession } from './session'
import { brand, useAnnouncement } from '../branding'
import TeamPicker from './TeamPicker.vue'

const icons: Record<string, typeof Activity> = {Activity, Box, Building2, Clock3, Cloud, Database, FolderGit2,
  HeartPulse, KeyRound, Layers, LayoutDashboard, LayoutGrid, Link2, Monitor, Package, Rocket, Server, Settings2, Terminal, Users, Workflow}
const session = useSession()
const protection = computed(() => session.user?.protected_until)
const protectionTime = computed(() => protection.value && new Date(protection.value).toLocaleString('zh-CN', {hour12:false}))
const minutesLeft = ref(0)
watch(protection, (until, _, cleanup) => {
  if (!until) return
  const tick = () => { minutesLeft.value = Math.max(1, Math.ceil((Date.parse(until) - Date.now()) / 60000)) }
  tick()
  const timer = window.setInterval(async () => {
    tick()
    try {
      await session.refreshProtection()
    } catch { /* Keep the read-only view until the server confirms the change. */ }
  }, 60000)
  cleanup(() => clearInterval(timer))
}, {immediate:true})
const { announcement, dismiss } = useAnnouncement(() => session.user?.id)
const route = useRoute()
const router = useRouter()
const status = ref('pending')
const compact = matchMedia('(max-width: 760px)')
const sidebar = ref(!compact.matches)
const navKey = computed(() => session.user?.id ? 'rock.nav.collapsed.v1.' + session.user.id : '')
const collapsed = ref(false)
watch(navKey, key => {
  collapsed.value = false
  try { if (key) collapsed.value = localStorage.getItem(key) === 'true' } catch { /* optional */ }
}, {immediate:true})
function toggleNav() {
  if (!navKey.value || compact.matches) return
  collapsed.value = !collapsed.value
  try { localStorage.setItem(navKey.value, String(collapsed.value)) } catch { /* Keep the in-page choice. */ }
}
const account = ref<HTMLDetailsElement>()
const search = ref<HTMLDialogElement>()
const query = ref('')
const busy = ref(false)
const allowed = computed(() => pages
  .filter(p => p.label && (!p.access || (p.access === 'admin' && session.admin))))
const groups = computed(() => {
  const links = allowed.value.filter(p => p.icon && p.group)
  return Array.from(new Set(links.map(p => p.group)), name => ({name, links: links.filter(p => p.group === name)}))
})
const matches = computed(() => {
  const q = query.value.trim().toLowerCase()
  const items = allowed.value.map(p => ({path:p.path, name:p.label!, group:p.group || 'Rock',
    icon:icons[p.icon || ''] || Settings2, keywords:p.path}))
  if (q && session.team) {
    const team = session.team.team_id
    for (const p of session.projects) items.push({name:p.name, group:'工程项目', icon:FolderGit2,
      path:'/projects/detail?' + new URLSearchParams({team, project:p.id}), keywords:`${p.project_number} ${p.slug}`})
  }
  return items.filter(p => `${p.name} ${p.group} ${p.keywords}`.toLowerCase().includes(q))
})
function showSearch() {
  query.value = ''
  search.value?.showModal()
  if (session.team && route.path !== '/workbench') session.loadProjects().catch(() => {})
}
function key(event: KeyboardEvent) {
  if (event.isComposing) return
  const items = Array.from(search.value!.querySelectorAll<HTMLElement>('input,a'))
  if (event.key === 'Enter' && event.target === items[0]) items[1]?.click()
  if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
  event.preventDefault()
  const offset = event.key === 'ArrowDown' ? 1 : -1
  items[(items.indexOf(event.target as HTMLElement) + offset + items.length) % items.length].focus()
}
function pick(id: string) {
  if (session.team?.team_id === id) return
  session.select(id)
  router.replace(route.meta.access && !session.admin ? '/workbench' : route.path)
}
function closeAccount() {
  if (!account.value?.open) return
  account.value.open = false
  account.value.querySelector('summary')?.focus()
}
function rememberBusiness() {
  if (!session.user) return
  const key = 'rock.business-return.' + session.user.id
  try {
    sessionStorage.removeItem(key)
    if (!session.team || session.team.platform || session.denied) return
    const view = route.path === '/runtime/resources' ? session.resourceView?.() : undefined
    sessionStorage.setItem(key, JSON.stringify({path:route.path, team:session.team.team_id, ...view}))
  } catch { /* Storage is optional. */ }
}
async function logout() {
  if (busy.value) return
  busy.value = true
  try {
    await request('/v1/auth/logout', {method:'POST', body:{}})
    session.login()
  } catch (e) {
    closeAccount()
    session.error = message(e)
    busy.value = false
  }
}
onMounted(async () => {
  compact.addEventListener('change', () => { sidebar.value = !compact.matches })
  document.addEventListener('pointerdown', event => {
    if (account.value && !account.value.contains(event.target as Node)) account.value.open = false
    if (compact.matches && !(event.target as Element).closest('#sidebar,#sidebar-toggle')) sidebar.value = false
  })
  if (session.noTeams) return
  try {
    const checks = await Promise.all(['/healthz','/readyz'].map(url => fetch(url, {cache:'no-store'})))
    status.value = checks.every(r => r.ok) ? 'success' : 'error'
  } catch { status.value = 'error' }
})
watch(() => route.path, () => {
  if (compact.matches) sidebar.value = false
  search.value?.close()
})
watch([() => route.path, collapsed, sidebar], () => {
  nextTick(() => document.querySelector('.side-link.active')?.scrollIntoView({block:'nearest'}))
}, {immediate:true})
</script>

<template>
  <a class="skip-link" href="#main">跳至主要内容</a>
  <div class="app-shell" :class="{'nav-collapsed':collapsed, 'account-only':session.noTeams}" @keydown.esc="compact.matches && (sidebar = false)">
    <header class="topbar">
      <span v-if="session.noTeams" class="brand" :title="brand.name"><img v-if="brand.logo_url" :src="brand.logo_url" alt="" @error="brand.logo_url = undefined"><Layers v-else /><strong>{{ brand.name }}</strong></span>
      <template v-else>
        <RouterLink class="brand" to="/workbench" :title="brand.name">
          <img v-if="brand.logo_url" :src="brand.logo_url" alt="" @error="brand.logo_url = undefined"><Layers v-else />
          <strong>{{ brand.name }}</strong>
        </RouterLink>
        <TeamPicker @pick="pick" />
        <button id="sidebar-toggle" aria-label="切换导航" title="切换导航" aria-controls="sidebar" :aria-expanded="sidebar" @click="sidebar = !sidebar"><Menu /></button>
        <nav class="breadcrumb" aria-label="当前位置">
          <template v-if="route.path !== '/runtime/resources'">
            <template v-if="route.meta.group"><span id="page-group">{{ route.meta.group }}</span><ChevronRight /></template>
            <span id="page-title" aria-current="page">{{ route.meta.label || route.meta.title }}</span>
          </template>
        </nav>
        <div class="search-slot">
          <button id="global-search" aria-haspopup="dialog" aria-label="全局搜索" title="全局搜索" @click="showSearch"><Search /><span>全局搜索</span></button>
        </div>
      </template>
      <details ref="account" id="account-menu" class="account-menu" @keydown.esc="closeAccount">
        <summary id="account-menu-toggle"><span id="account-avatar" class="account-avatar" aria-hidden="true">{{ session.user?.display_name?.[0] || 'R' }}</span>
          <span id="account-display-name">{{ session.user?.display_name }}</span><span data-icon="ChevronDown"><ChevronDown /></span></summary>
        <div class="account-dropdown">
          <div class="account-dropdown-profile"><strong id="account-menu-name">{{ session.user?.display_name }}</strong><span id="account-email-label">{{ session.user?.email }}</span>
            <span v-if="protection">只读保护 · 剩余 {{ Math.floor(minutesLeft / 60) }} 小时 {{ minutesLeft % 60 }} 分钟</span>
          </div>
          <a id="identity-link" href="/settings/identity"><UserRound />个人设置</a>
          <a v-if="!session.noTeams" id="debug-link" href="/system/requests"><CodeXml />API 调试</a>
          <a v-if="session.user?.platform_admin" id="admin-entry" href="/admin" @click="rememberBusiness"><ShieldCheck />平台管理</a>
          <button id="logout-button" :disabled="busy" @click="logout"><ArrowLeft />退出登录</button>
        </div>
      </details>
    </header>
    <dialog v-if="!session.noTeams" ref="search" id="search-dialog" aria-label="全局搜索" @keydown="key">
      <div class="search-heading"><Search />
        <input id="search-input" v-model="query" type="search" placeholder="搜索功能、工程项目" aria-label="搜索功能、工程项目" autocomplete="off" autofocus>
        <button aria-label="关闭" title="关闭" @click="search?.close()"><X /></button>
      </div>
      <div id="search-results">
        <a v-for="item in matches" :key="item.path" :href="item.path"><component :is="item.icon" />{{ item.name }}<small>{{ item.group }}</small></a>
        <template v-if="!matches.length">没有匹配项</template>
      </div>
    </dialog>
    <aside v-if="!session.noTeams" id="sidebar" class="sidebar" aria-label="页面导航" :hidden="!sidebar">
      <nav class="side-nav" id="main-nav" aria-label="主导航">
        <RouterLink class="side-link" active-class="active" to="/workbench"><LayoutDashboard aria-hidden="true" /><span class="side-label">工作台</span></RouterLink>
        <div v-for="group in groups" :key="group.name" class="nav-group" :id="group.name === '团队管理' ? 'team-admin-navigation' : undefined">
          <h2 class="nav-group-title">{{ group.name }}</h2>
          <div :id="group.name === '研发中心' ? 'nav-dev' : undefined">
            <template v-for="link in group.links" :key="link.path">
              <RouterLink v-if="link.entry === 'console'" :to="link.path" class="side-link" active-class="active"><component :is="icons[link.icon!]" aria-hidden="true" /><span class="side-label">{{ link.label }}</span></RouterLink>
              <a v-else class="side-link" :href="link.path"><component :is="icons[link.icon!]" aria-hidden="true" /><span class="side-label">{{ link.label }}</span><span v-if="link.path === '/system/status'" id="api-summary-dot" class="state-dot" :class="status" :title="status === 'success' ? '服务就绪' : status === 'error' ? '服务未就绪' : '检查中'"></span></a>
            </template>
          </div>
        </div>
      </nav>
      <button id="nav-collapse" type="button" aria-controls="main-nav" :aria-expanded="!collapsed"
        :aria-label="collapsed ? '展开主导航' : '收起主导航'" :disabled="!navKey" @click="toggleNav">
        <PanelLeftOpen v-if="collapsed" aria-hidden="true" /><PanelLeftClose v-else aria-hidden="true" />
      </button>
    </aside>
    <div class="main-column">
      <main id="main" tabindex="-1">
        <div v-if="protection" class="platform-notice warning" role="status">账号处于只读保护期，将于 {{ protectionTime }} 恢复原有权限。</div>
        <div v-if="announcement" class="platform-notice" :class="announcement.level" role="status">
          <span>{{ announcement.text }}</span>
          <button v-if="announcement.dismissible" type="button" aria-label="关闭公告" title="关闭公告" @click="dismiss"><X :size="18" /></button>
        </div>
        <div v-if="session.error || session.denied" id="auth-error" class="inline-feedback error" role="alert">{{ session.error || '链接中的团队不可用，请重新选择。' }}</div>
        <RouterView v-if="session.user && (!route.meta.access || session.admin)" :key="session.generation" @pick="pick" />
      </main>
    </div>
  </div>
</template>
