import { inject, type InjectionKey } from 'vue'

interface ListState { query:string; status:string; page:number; scroll:number }
interface Workspace {
  lists: Map<string, ListState>
  navigate: (kind:string, namespace:string, uid?:string, logs?:boolean) => void
  refresh: () => void
}

export const workspaceKey: InjectionKey<Workspace> = Symbol('resource-workspace')
export const useWorkspace = () => inject(workspaceKey)!

export function age(created:string, observed?:string) {
  const seconds = Math.max(0, Math.floor(((observed ? Date.parse(observed) : Date.now()) - Date.parse(created))/1000))
  if (!Number.isFinite(seconds)) return '未知'
  if (seconds < 60) return `${seconds}s`
  if (seconds < 3600) return `${Math.floor(seconds/60)}m`
  if (seconds < 86400) return `${Math.floor(seconds/3600)}h`
  return `${Math.floor(seconds/86400)}d`
}
