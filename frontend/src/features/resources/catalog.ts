import type { Component } from 'vue'
import type { Controller } from './resourceTrail'
import { FileSliders, Globe, HardDrive, KeyRound, Network, ScrollText } from '@lucide/vue'
import { workloadKinds } from './workload'
import Workloads from './Workloads.vue'
import Inventory from './Inventory.vue'
import Events from './Events.vue'

export interface WideCell { column:string; value:string }

export interface ResourceMetadata {
  uid: string
  name: string
  created: string
  terminating?: boolean
  wide?: WideCell[]
}

export interface ResourceKind {
  path: string
  label: string
  icon: Component
}

export interface ResourceViewProps<T> {
  scope?: Controller
  focus?: string
  observed?: string
  kind: ResourceKind
  namespace: string
  items: T[]
}

// Each group supplies a view for its own item schema. Only registered kinds are requested.
export interface ResourceGroup {
  name: string
  kinds: ResourceKind[]
  view: Component
}

export const groups: ResourceGroup[] = [
  {name:'工作负载', view:Workloads, kinds:workloadKinds.filter(k => k.path !== 'replicasets')},
  {name:'网络', view:Inventory, kinds:[
    {path:'services', label:'Service', icon:Network},
    {path:'ingresses', label:'Ingress', icon:Globe},
  ]},
  {name:'配置', view:Inventory, kinds:[
    {path:'configmaps', label:'ConfigMap', icon:FileSliders},
    {path:'secrets', label:'Secret', icon:KeyRound},
  ]},
  {name:'存储', view:Inventory, kinds:[
    {path:'persistentvolumeclaims', label:'PVC', icon:HardDrive},
  ]},
  {name:'诊断', view:Events, kinds:[{path:'events', label:'Events', icon:ScrollText}]},
]

export const kinds = groups.flatMap(g => g.kinds)

export function menuLabel(kind: ResourceKind) {
  if (kind.path === 'persistentvolumeclaims') return 'PersistentVolumeClaims'
  if (kind.path === 'events') return 'Events'
  return kind.label + (kind.path === 'ingresses' ? 'es' : 's')
}
