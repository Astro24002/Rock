<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { ArrowUpRight, Box, ChevronRight, CircleAlert, FolderGit2, Package, RefreshCw, Server, ShieldCheck, Terminal, Users } from '@lucide/vue'
import { roleText, useSession } from '../app/session'
import { message } from '../api/client'

interface Deployment {
  id: string; application: string; environment: string; created_at: string
  revision: number; config_version: number; status: string
}
interface Runtime {
  environment_id: string; environment: string; binding_id: string; application: string
  revision: number; deployment_id: string; namespace: string; status: string; runtime: {health:string}
}
interface Review { id: string; binding_id: string; environment: string; expires_at: string }
interface Application { id: string; name: string; slug: string; archived: boolean; version: number }
const states: Record<string, [string,string]> = {
  succeeded:['成功','success'], failed:['失败','error'], uncertain:['待核对','warning'],
  applying:['部署中','warning'], queued:['已受理','neutral'], observing:['等待就绪','warning'],
  healthy:['健康','success'], progressing:['滚动中','warning'], drifted:['配置漂移','error'],
  unknown:['未知','neutral'], degraded:['异常','error'], not_deployed:['未部署','neutral'],
}
const badge = (key: string) => states[key] || states.unknown
const shortcuts = [
  {name:'工程项目', href:'/projects', icon:FolderGit2}, {name:'制品仓库', href:'/artifacts', icon:Package},
  {name:'开发空间', href:'/workspaces', icon:Terminal},
]
defineEmits<{pick: [id: string]}>()
const session = useSession()
const url = (path: string, params: Record<string,string>) => path + '?' + new URLSearchParams({team:session.team!.team_id, ...params})
const date = (at: string) => new Date(at).toLocaleString('zh-CN',{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false})
const deployments = ref<Deployment[]>([])
const runtime = ref<Runtime[]>([])
const apps = ref<Application[]>([])
const reviews = ref<Review[]>([])
const errors = ref<Record<string,string>>({})
const busy = ref(false)
const updated = ref('')
const environments = computed(() => {
  const groups = new Map<string, {name:string; items:Runtime[]}>()
  for (const r of runtime.value) {
    if (!groups.has(r.environment_id)) groups.set(r.environment_id, {name:r.environment, items:[]})
    if (r.binding_id) groups.get(r.environment_id)!.items.push(r)
  }
  return groups
})
const tasks = computed(() => runtime.value.filter(x => x.binding_id && x.deployment_id &&
  (['failed','uncertain'].includes(x.status) || ['degraded','unknown','drifted'].includes(x.runtime.health)))
  .slice(0,6).map(x => ({...x, badge:badge(['failed','uncertain'].includes(x.status) ? x.status : x.runtime.health)})))
const activityNames: Record<string,string> = {code:'最新代码分支',integration:'最新集成分支',deployment:'最新部署镜像'}
const projects = computed(() => session.projects.map(p => {
  const events = Object.entries(p.activity || {}).flatMap(([type, event]) => event ? [{...event, type, time:Date.parse(event.at)}] : [])
  const latest = events.sort((a,b) => b.time - a.time)[0]
  return {...p, latest, time: latest?.time || 0}
}).sort((a,b) => b.time - a.time).slice(0,6))

let timer: number | undefined
let disposed = false
async function refresh() {
  if (busy.value || !session.team) return
  clearTimeout(timer)
  busy.value = true
  const signal = session.signal
  const failures: Record<string,string> = {}
  async function read<T>(key: string, result: Promise<T>, fallback: T) {
    try { return (await result) ?? fallback }
    catch (e) { failures[key] = message(e); return fallback }
  }
  const [feed, rows, applications, pending] = await Promise.all([
    read('feed', session.api<Deployment[]>('/deployments'), []),
    read('runtime', session.api<Runtime[]>('/runtime'), []),
    read('apps', session.api<{items:Application[]}>('/applications'), {items:[]}),
    session.publisher ? read('pending', session.api<Review[]>('/approvals/pending'), []) : [],
    read('projects', session.loadProjects(), undefined),
  ])
  if (disposed || signal.aborted) return
  deployments.value = feed.slice(0,5)
  runtime.value = rows
  apps.value = (applications.items || []).slice(0,6)
  reviews.value = pending
  errors.value = failures
  busy.value = false
  updated.value = new Date().toLocaleTimeString('zh-CN',{hour12:false})
  timer = window.setTimeout(refresh, 30000)
}
onMounted(refresh)
onUnmounted(() => { disposed = true; clearTimeout(timer) })
</script>

<template>
  <section v-if="session.noTeams" data-page="/workbench" id="no-team" aria-labelledby="no-team-title">
    <Users :size="36" aria-hidden="true" />
    <h1 id="no-team-title">尚未加入团队</h1>
    <p>请联系管理员将你加入团队。</p>
    <a class="button" href="/settings/identity">个人设置</a>
  </section>
  <section v-else data-page="/workbench" class="wb-page">
    <div class="wb-heading"><h1>交付工作台</h1><time>{{ updated && '更新于 ' + updated }}</time>
      <button title="刷新工作台" aria-label="刷新工作台" :disabled="busy || !session.team" @click="refresh"><RefreshCw :size="17" /></button>
    </div>
    <div id="wb-body">
      <div v-if="!session.team" class="wb-chooser">
        <h2>选择团队</h2>
        <button v-for="t in session.teams" :key="t.team_id" class="wb-choice" @click="$emit('pick', t.team_id)">
          <span class="wb-icon"><Users /></span>{{ t.name }}<small>{{ roleText(t) }}</small><span class="wb-icon"><ChevronRight /></span>
        </button>
      </div>
      <p v-else-if="!updated" role="status">读取中…</p>
      <div v-else class="wb-layout">
        <div :class="{'wb-projects-first': !errors.feed && !deployments.length}">
          <section>
            <header><h2>环境部署</h2><a href="/runtime">环境总览<ArrowUpRight /></a></header>
            <p v-if="errors.runtime" class="wb-empty">{{ errors.runtime }}</p>
            <div v-else-if="!runtime.length" class="wb-setup"><span class="wb-icon"><Server /></span><strong>暂无运行环境</strong>
              <RouterLink v-if="session.admin" class="button" to="/team/environments">管理环境</RouterLink>
            </div>
            <div v-for="[id, env] in environments" :key="id" class="wb-env">
              <strong>{{ env.name }}<small>{{ env.items.filter(x => x.runtime.health === 'healthy').length }} / {{ env.items.length }} 健康</small></strong>
              <div v-if="env.items.length" class="wb-strip">
                <a v-for="x in env.items" :key="x.binding_id" :href="url('/runtime',{binding:x.binding_id})" class="wb-service" :class="x.runtime.health">
                  <b>{{ x.application }}</b><small>{{ x.revision ? `R${x.revision} · ` : '' }}{{ badge(x.runtime.health)[0] }}</small>
                </a>
              </div>
              <a v-else href="/applications" class="wb-empty">暂无绑定应用</a>
            </div>
          </section>
          <section>
            <header><h2>最近发布</h2><a href="/releases">发布管理<ArrowUpRight /></a></header>
            <p v-if="!deployments.length" class="wb-empty">{{ errors.feed || '暂无发布记录' }}</p>
            <table v-else>
              <thead><tr><th>应用 / 环境</th><th>版本</th><th>部署结果</th><th>发起时间</th></tr></thead>
              <tbody><tr v-for="d in deployments" :key="d.id">
                <td><a class="wb-name" :href="url('/releases',{deployment:d.id})">{{ d.application }}<small>{{ d.environment }}</small></a></td>
                <td><code>R{{ d.revision }} / C{{ d.config_version }}</code></td>
                <td><span class="badge" :class="badge(d.status)[1]">{{ badge(d.status)[0] }}</span></td><td><time>{{ date(d.created_at) }}</time></td>
              </tr></tbody>
            </table>
          </section>
          <section>
            <header><h2>工程动态</h2><a href="/projects">工程项目<ArrowUpRight /></a></header>
            <p v-if="errors.projects || !projects.length" class="wb-empty">{{ errors.projects || '暂无工程项目' }}</p>
            <template v-else>
              <a v-for="p in projects" :key="p.id" :href="url('/projects/detail',{project:p.id})" class="wb-item">
                <span class="wb-icon"><FolderGit2 /></span><div><strong>{{ p.name }}</strong><small>{{ p.project_number || p.slug }}</small></div>
                <template v-if="p.latest"><code :title="activityNames[p.latest.type] + ' · ' + p.latest.value">{{ p.latest.value }}</code><time>{{ date(p.latest.at) }}</time></template>
                <small v-else class="wb-url">{{ p.repository_url }}</small>
              </a>
            </template>
          </section>
        </div>
        <div>
          <section>
            <header><h2>待处理</h2></header>
            <p v-if="errors.pending" class="wb-empty">{{ errors.pending }}</p>
            <p v-if="errors.runtime" class="wb-empty">运行状态暂不可用</p>
            <p v-if="!errors.pending && !errors.runtime && !reviews.length && !tasks.length" class="wb-empty">暂无待处理事项</p>
            <a v-for="p in reviews" :key="p.id" class="wb-item" :href="url('/runtime',{binding:p.binding_id,review:p.id})">
              <span class="wb-icon"><ShieldCheck /></span><div><strong>{{ runtime.find(x => x.binding_id === p.binding_id)?.application || p.environment }}</strong><small>{{ p.environment }} · 截止 {{ date(p.expires_at) }}</small></div><span class="badge warning">待审批</span>
            </a>
            <a v-for="x in tasks" :key="x.binding_id" class="wb-item" :href="url('/runtime',{binding:x.binding_id})">
              <span class="wb-icon"><CircleAlert /></span><div><strong>{{ x.application }}</strong><small>{{ x.environment }} · {{ x.namespace }}</small></div><span class="badge" :class="x.badge[1]">{{ x.badge[0] }}</span>
            </a>
          </section>
          <section>
            <header><h2>应用</h2><a href="/applications">应用管理<ArrowUpRight /></a></header>
            <p v-if="!apps.length" class="wb-empty">{{ errors.apps || '暂无应用' }}</p>
            <a v-for="a in apps" :key="a.id" class="wb-item" :href="url('/applications',{releases:a.id})">
              <span class="wb-icon"><Box /></span><div><strong>{{ a.name }}</strong><small>{{ a.slug }}</small></div>
              <span v-if="a.archived" class="badge neutral">已归档</span><code v-else>v{{ a.version }}</code>
            </a>
          </section>
          <section>
            <header><h2>常用入口</h2></header>
            <a v-for="s in shortcuts" :key="s.href" :href="s.href" class="wb-shortcut"><span class="wb-icon"><component :is="s.icon" /></span>{{ s.name }}<span class="wb-icon"><ChevronRight /></span></a>
          </section>
        </div>
      </div>
    </div>
  </section>
</template>
