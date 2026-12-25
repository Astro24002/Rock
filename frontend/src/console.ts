import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, createWebHistory, type RouteComponent } from 'vue-router'
import Shell from './app/Shell.vue'
import { useSession } from './app/session'
import Workbench from './features/Workbench.vue'
import Environments from './features/Environments.vue'
import Resources from './features/Resources.vue'
import Headlamp from './features/Headlamp.vue'
import pages from './routes.json'

const app = createApp(Shell).use(createPinia())
const session = useSession()
const views: Record<string, RouteComponent> = {
  '/workbench': Workbench, '/team/environments': Environments, '/runtime/resources': Resources,
  '/runtime/headlamp': Headlamp,
}
const router = createRouter({
  history: createWebHistory(),
  routes: pages.filter(p => p.entry === 'console').map(page => ({
    path: page.path, component: views[page.path], meta: page,
  })),
  scrollBehavior: (_to, _from, saved) => saved || {top: 0},
})
router.beforeEach(async to => {
  await session.initialize(to.query.team)
  if (session.noTeams) {
    if (to.fullPath !== '/workbench') return {path:'/workbench', replace:true}
    return
  }
  if (to.meta.feature === 'headlamp' && !session.user?.headlamp) {
    return {path:'/workbench', replace:true}
  }
  if (session.user && to.meta.access === 'admin' && !session.admin) {
    if (!session.denied) session.error = session.team ? '仅团队管理员可管理环境。' : '请先选择具有管理权限的团队。'
    return {path:'/workbench', query:to.query.team === undefined ? {} : {team:to.query.team}, replace:true}
  }
})
router.afterEach(to => { document.title = `${session.noTeams ? '尚未加入团队' : to.meta.title} · Rock` })
window.addEventListener('rock-session-expired', () => session.login(true))
window.addEventListener('pagehide', () => session.reset())
window.addEventListener('pageshow', e => { if (e.persisted) location.reload() })
app.use(router)
router.isReady().then(() => {
  if (session.noTeams && session.user?.platform_admin) location.replace('/admin')
  else app.mount('#console')
})
