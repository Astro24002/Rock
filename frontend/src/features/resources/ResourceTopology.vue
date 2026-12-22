<script setup lang="ts">
import { computed } from 'vue'
import { useSession } from '../../app/session'
import ResourceBranch, { type Branch, type ResourceNode } from './ResourceBranch.vue'

interface Application {
  application_id: string
  application: string
  binding_id: string
  release_id?: string
  version?: string | number
  component?: string
}
export interface Topology { nodes: ResourceNode[]; applications: Application[] }

const props = defineProps<{topology: Topology; uid: string}>()
const session = useSession()
const roots = computed(() => {
  const nodes = new Map<string, Branch>()
  for (const node of props.topology.nodes || []) nodes.set(node.uid, {...node, children:[]})
  const roots: Branch[] = []
  for (const node of nodes.values()) {
    const parent = node.owner_uid && nodes.get(node.owner_uid)
    if (parent) parent.children.push(node)
    else roots.push(node)
  }
  return roots
})

function link(path: string, params: Record<string, string>) {
  return path + '?' + new URLSearchParams({team:session.team!.team_id, ...params})
}
</script>

<template>
  <section class="resource-topology">
    <h3>资源归属</h3>
    <ResourceBranch v-if="roots.length" :nodes="roots" :uid="uid" />
    <p v-else>暂无资源节点。</p>
    <h3>关联应用</h3>
    <template v-if="topology.applications?.length">
      <div v-for="(app, i) in topology.applications" :key="i" class="resource-binding">
        <strong :title="app.application_id">{{ app.application }}</strong>
        <span v-if="app.component">组件 {{ app.component }}</span>
        <span v-if="app.version != null">版本 {{ app.version }}</span>
        <span v-if="app.release_id">发布 ID {{ app.release_id }}</span>
        <a :href="link('/applications', {releases:app.application_id})">发布版本</a>
        <a v-if="app.binding_id" :href="link('/runtime', {binding:app.binding_id})">运行环境</a>
      </div>
    </template>
    <p v-else>暂无关联应用。</p>
  </section>
</template>
