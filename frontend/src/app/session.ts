import { computed, ref, shallowRef } from 'vue'
import { defineStore } from 'pinia'
import { message, request, type Options } from '../api/client'

const labels = {admin:'团队管理员', developer:'开发人员', release_manager:'发布负责人', viewer:'只读成员'}
type Role = keyof typeof labels
export interface Membership { role?: Role; roles?: Role[] }
interface Team extends Membership { team_id: string; name: string; is_default?: boolean; platform?: boolean }
interface User {
  protected_until?: string
  id: string; display_name: string; email: string; platform_admin: boolean
  native_resources?: boolean
  platform_version?: string
}
export interface Project {
  id: string; name: string; slug: string; project_number: string; repository_url: string
  activity?: Record<string, {at: string; value: string} | null>
}

export function roles(member?: Membership) {
  const values = member?.roles?.length ? member.roles : [member?.role]
  const assigned = (Object.keys(labels) as Role[]).filter(role => values.includes(role))
  return assigned.length > 1 ? assigned.filter(role => role !== 'viewer') : assigned
}
export const roleText = (team: Team) => team.platform ? '平台管理员' : roles(team).map(role => labels[role]).join('、')

export const useSession = defineStore('session', () => {
  const user = ref<User>()
  const teams = ref<Team[]>([])
  const noTeams = computed(() => !!user.value && !teams.value.length)
  const team = ref<Team>()
  const error = ref('')
  const denied = ref(false)
  const projects = ref<Project[]>([])
  const resourceView = shallowRef<() => object>()
  const admin = computed(() => !team.value?.platform && roles(team.value).includes('admin'))
  const canDevelop = computed(() => !team.value?.platform && roles(team.value).some(r => r === 'admin' || r === 'developer'))
  const canReadConfiguration = computed(() => canDevelop.value || !team.value?.platform && roles(team.value).includes('release_manager'))
  const publisher = computed(() => roles(team.value).includes('release_manager'))
  const key = () => 'rock.current-team.' + user.value?.id
  const generation = ref(0)
  const scope = shallowRef(new AbortController())
  const signal = computed(() => scope.value.signal)

  function reset() {
    scope.value.abort()
    scope.value = new AbortController()
    generation.value++
    projects.value = []
    resourceView.value = undefined
    team.value = undefined
    error.value = ''
  }
  function select(id: unknown) {
    const next = teams.value.find(t => t.team_id === id)
    denied.value = id !== undefined && !next
    if (next !== team.value) reset()
    team.value = next
    try {
      if (next) sessionStorage.setItem(key(), next.team_id)
      else sessionStorage.removeItem(key())
    } catch { /* Storage is optional. */ }
  }
  async function initialize(linked: unknown) {
    if (!user.value) {
      const active = signal.value
      try {
        const [me, memberships] = await Promise.all([
          request<User>('/v1/me', {signal:active}), request<Team[]>('/v1/me/teams', {signal:active}),
        ])
        if (active.aborted) return
        if (!Array.isArray(memberships)) throw new Error('Invalid memberships')
        user.value = me
        teams.value = memberships
        let stored: string | null = null
        try {
          if (!sessionStorage.getItem('rock.fresh-login')) stored = sessionStorage.getItem(key())
          sessionStorage.removeItem('rock.fresh-login')
          if (noTeams.value) sessionStorage.removeItem('rock.business-return.' + me.id)
        } catch { /* optional */ }
        if (linked === undefined && teams.value.some(t => t.team_id === stored)) linked = stored
        if (linked === undefined) linked = teams.value.find(t => t.is_default)?.team_id
      } catch (cause) {
        if (!active.aborted) error.value = message(cause)
        return
      }
    }
    if (linked !== undefined || !team.value) select(noTeams.value ? undefined : linked)
  }
  async function refreshProtection() {
    const active = signal.value
    const me = await request<User>('/v1/me', {signal:active})
    if (active.aborted || me.id !== user.value?.id || me.protected_until === user.value.protected_until) return
    const memberships = await request<Team[]>('/v1/me/teams', {signal:active})
    if (active.aborted || !Array.isArray(memberships)) return
    user.value = me
    teams.value = memberships
    if (team.value) select(team.value.team_id)
  }
  function login(expired = false) {
    try {
      sessionStorage.removeItem(key())
      sessionStorage.removeItem('rock.business-return.' + user.value?.id)
      if (expired) sessionStorage.setItem('rock.login.notice','session-expired')
    } catch { /* optional */ }
    reset()
    user.value = undefined
    teams.value = []
    location.replace('/login')
  }
  function api<T>(path: string, options: Pick<Options, 'body' | 'method'> = {}) {
    if (!team.value) throw new Error('No active team')
    return request<T>(path, {...options, team: team.value.team_id, signal: signal.value})
  }
  async function loadProjects() {
    const active = signal.value
    const result = await api<Project[]>('/projects')
    if (!active.aborted) projects.value = result || []
  }
  return {user, teams, noTeams, team, error, denied, admin, publisher, canCreateResources:canDevelop, canReadSecrets:canDevelop, canReadConfiguration, projects, generation, signal, resourceView,
    initialize, refreshProtection, select, login, api, loadProjects, reset}
})
