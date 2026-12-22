import { Box, Boxes, CalendarClock, Copy, Layers, ListChecks, Server } from '@lucide/vue'
import type { ResourceKind } from './catalog'

export const workloadKinds: ResourceKind[] = [
  {path:'pods', label:'Pod', icon:Box},
  {path:'deployments', label:'Deployment', icon:Boxes},
  {path:'replicasets', label:'ReplicaSet', icon:Copy},
  {path:'statefulsets', label:'StatefulSet', icon:Layers},
  {path:'daemonsets', label:'DaemonSet', icon:Server},
  {path:'jobs', label:'Job', icon:ListChecks},
  {path:'cronjobs', label:'CronJob', icon:CalendarClock},
]

interface Container {
  name: string
  image: string
  image_id?: string
  init: boolean
  ready: boolean
  restarts: number
  state?: string
  last_reason?: string
}

export interface Workload {
  uid: string
  name: string
  created: string
  owner?: string
  node?: string
  schedule?: string
  status: string
  reason?: string
  ready: number
  desired: number
  restarts: number
  containers: Container[]
}

export function tone(status: string) {
  if (['Running','Ready','Succeeded','Complete','Scheduled'].includes(status)) return 'success'
  if (['Failed','NotReady'].includes(status)) return 'error'
  if (['Pending','Terminating','Suspended','Unknown'].includes(status)) return 'warning'
  return ''
}

export function matches(w: Workload, query: string) {
  const contains = (s?: string) => s?.toLowerCase().includes(query)
  return [w.name, w.uid, w.node, w.owner, w.reason, w.schedule].some(contains) ||
    w.containers.some(c => [c.name, c.image, c.image_id, c.state, c.last_reason].some(contains))
}
