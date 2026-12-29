import { inject, type InjectionKey } from 'vue'

export interface ListState { query:string; status:string; page:number; scroll:number; pageSize?:number }
interface Workspace {
  lists: Map<string, ListState>
  detail: {uid:string; tab:string}
  navigate: (kind:string, namespace:string, uid?:string, logs?:boolean) => void
  refresh: () => void
}

export const workspaceKey: InjectionKey<Workspace> = Symbol('resource-workspace')
export const useWorkspace = () => inject(workspaceKey)!

export function restoreResourceView(user:string, team:string, lists:Map<string,ListState>) {
  const detail = {uid:'', tab:''}
  try {
    const key = 'rock.business-return.' + user
    const saved = JSON.parse(sessionStorage.getItem(key) || 'null')
    if (saved?.path !== '/runtime/resources' || saved.team !== team) return detail
    sessionStorage.removeItem(key)
    const {query, list, tab} = saved
    const params = new URLSearchParams(location.search)
    if (!query || params.get('team') !== team || !query.namespace || !query.kind ||
        !Object.entries(query).every(([k,v]) => params.get(k) === v)) return detail
    if (list && typeof list.query === 'string' && typeof list.status === 'string' &&
        Number.isSafeInteger(list.page) && list.page > 0 && Number.isFinite(list.scroll)) {
      lists.set(`${query.namespace}/${query.kind}/${query.owner_uid || ''}`, list)
    }
    if (typeof tab === 'string') {
      detail.uid = query.resource_uid || query.pod_uid || ''
      detail.tab = tab
    }
  } catch { /* Invalid or disabled tab storage must not prevent a fresh load. */ }
  return detail
}

export function age(created:string, observed?:string) {
  const seconds = Math.max(0, Math.floor(((observed ? Date.parse(observed) : Date.now()) - Date.parse(created))/1000))
  if (!Number.isFinite(seconds)) return '未知'
  if (seconds < 60) return `${seconds}s`
  if (seconds < 3600) return `${Math.floor(seconds/60)}m`
  if (seconds < 86400) return `${Math.floor(seconds/3600)}h`
  return `${Math.floor(seconds/86400)}d`
}
