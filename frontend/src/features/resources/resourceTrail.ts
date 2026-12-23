import type { LocationQuery } from 'vue-router'
import { ApiError } from '../../api/client'
import type { ResourceNode } from './ResourceBranch.vue'
import type { Topology } from './ResourceTopology.vue'

export type Controller = Pick<ResourceNode, 'uid'|'kind'|'name'>
export type ResourceRef = Pick<ResourceNode, 'uid'|'name'|'owner_uid'>

export function parents(uid:string, nodes:ResourceNode[] = []) {
  const byId = new Map(nodes.map(node => [node.uid, node]))
  const chain: Controller[] = []
  let current = byId.get(uid)
  while (current?.owner_uid && byId.delete(current.uid)) {
    current = byId.get(current.owner_uid)
    if (current && current.kind !== 'replicasets') chain.unshift(current)
  }
  return chain
}

export function scopeQuery(owner?: Controller) {
  return owner && {owner_kind:owner.kind, owner_name:owner.name, owner_uid:owner.uid}
}

export function readScope(query:LocationQuery) {
  const {owner_kind:kind, owner_name:name, owner_uid:uid} = query
  if (kind === undefined && name === undefined && uid === undefined) return
  const allowed = query.kind === 'pods' ? ['deployments','statefulsets','daemonsets','jobs'] : query.kind === 'jobs' ? ['cronjobs'] : []
  if (!query.team || !query.namespace || query.pod_uid !== undefined || query.resource_uid !== undefined || query.create !== undefined ||
      typeof kind !== 'string' || !allowed.includes(kind) || typeof name !== 'string' || !/^[a-z0-9][a-z0-9.-]*$/.test(name) ||
      typeof uid !== 'string' || !/^[a-zA-Z0-9-]+$/.test(uid)) throw new ApiError('资源范围无效，请重新选择资源。', 400)
  return {kind, name, uid}
}

export function topologyPath(namespace:string, owner:Controller) {
  return '/resources/namespaces/' + [namespace, owner.kind, owner.name, owner.uid, 'topology'].map(encodeURIComponent).join('/')
}

// A Deployment can own several ReplicaSets during a rollout. Never match Pod name prefixes.
export function children(graph:Topology, owner:Controller, kind:string) {
  const root = graph.nodes.find(n => n.uid === owner.uid && n.name === owner.name && n.kind === owner.kind)
  if (!root) throw new ApiError('上级资源已变更，请刷新。', 409)
  const ids = new Set([root.uid])
  if (root.kind === 'deployments') {
    for (const n of graph.nodes) if (n.kind === 'replicasets' && n.owner_uid === root.uid) ids.add(n.uid)
  }
  return graph.nodes.filter(n => n.kind === kind && n.owner_uid && ids.has(n.owner_uid))
}
