import { Box, Boxes, CalendarClock, Copy, Layers, ListChecks, Server } from '@lucide/vue'
import type { ResourceKind, ResourceMetadata } from './catalog'

export const workloadKinds: ResourceKind[] = [
  {path:'pods', label:'Pod', icon:Box},
  {path:'deployments', label:'Deployment', icon:Boxes},
  {path:'replicasets', label:'ReplicaSet', icon:Copy},
  {path:'statefulsets', label:'StatefulSet', icon:Layers},
  {path:'daemonsets', label:'DaemonSet', icon:Server},
  {path:'jobs', label:'Job', icon:ListChecks},
  {path:'cronjobs', label:'CronJob', icon:CalendarClock},
]

export interface Container {
  name: string
  image: string
  image_id?: string
  init: boolean
  ready: boolean
  restarts: number
  state?: string
  last_reason?: string
}

export interface Workload extends ResourceMetadata {
  owner?: string
  owner_uid?: string
  node?: string
  pod_ip?: string
  strategy?: string
  updated?: number
  available?: number
  schedule?: string
  status: string
  phase?: string
  reason?: string
  ready: number
  desired: number
  restarts: number
  containers: Container[]
}

export function statusLabel(w: Pick<Workload, 'status'|'reason'>) {
  return ['Failed','Pending','NotReady'].includes(w.status) && w.reason ? w.reason : w.status
}

export function statusGroup(w: Workload) {
  const names: Record<string,string> = {Running:'运行中', Ready:'就绪', NotReady:'未就绪', Failed:'异常',
    Complete:'已完成', Succeeded:'已完成', Scheduled:'已调度', Suspended:'已暂停', Idle:'空闲',
    Terminating:'终止中', Pending:'等待中', Unknown:'未知'}
  if (w.reason && /BackOff|Error|Failed|ErrImagePull/.test(w.reason)) return '异常'
  return names[w.status] || w.status
}

export function shortImage(image:string) {
  return image.slice(image.lastIndexOf('/')+1).replace(/(@sha256:[a-f0-9]{12})[a-f0-9]+$/, '$1…')
}

export function splitImage(image:string) {
  const [repository, digest=''] = image.split('@')
  // A colon in the registry address is not a tag separator.
  const colon = repository.lastIndexOf(':')
  const tagged = colon > repository.lastIndexOf('/')
  return {IMAGE_NAME:tagged ? repository.slice(0,colon) : repository,
    IMAGE_TAG:tagged ? repository.slice(colon+1) : '', IMAGE_DIGEST:digest}
}

export function tone(status: string) {
  if (['Running','Ready','Succeeded','Complete','Scheduled'].includes(status)) return 'success'
  if (['Failed','NotReady'].includes(status)) return 'error'
  if (['Pending','Terminating','Suspended','Unknown'].includes(status)) return 'warning'
  return ''
}

export function matches(w: Workload, query: string) {
  const contains = (s?: string) => s?.toLowerCase().includes(query)
  return [w.name, w.uid, w.node, w.pod_ip, w.owner, w.reason, w.schedule].some(contains) ||
    w.containers.some(c => [c.name, c.image, c.image_id, c.state, c.last_reason].some(contains))
}
