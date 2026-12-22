import type { Component } from 'vue'
import { FileSliders, Globe, HardDrive, KeyRound, Network } from '@lucide/vue'
import { workloadKinds } from './workload'
import Workloads from './Workloads.vue'
import Inventory from './Inventory.vue'

export interface ResourceMetadata {
  uid: string
  name: string
  created: string
  terminating?: boolean
}

export interface ResourceKind {
  path: string
  label: string
  icon: Component
}

export interface ResourceViewProps<T> {
  focus?: string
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
  {name:'工作负载', view:Workloads, kinds:workloadKinds},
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
]
