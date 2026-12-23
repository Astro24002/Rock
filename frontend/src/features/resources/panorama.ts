import { kinds } from './catalog'
import { tone, workloadKinds } from './workload'
import type { ResourceNode } from './ResourceBranch.vue'

export interface PanoramaNode extends ResourceNode {
  targets?: string[]
  restarts?: number
}

export const types = new Map([...kinds, ...workloadKinds].map(k => [k.path,k]))
export function statusTone(status: string) {
  if (status === 'Bound') return 'success'
  if (status === 'Lost') return 'error'
  return tone(status)
}
