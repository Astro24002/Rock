<script setup lang="ts">
import { Container } from '@lucide/vue'
import { tone, workloadKinds } from './workload'

export interface ResourceNode {
  uid: string
  kind: string
  name: string
  owner_uid?: string
  status: string
  containers?: string[]
}
export interface Branch extends ResourceNode { children: Branch[] }

defineProps<{nodes: Branch[]; uid: string}>()
</script>

<template>
  <ul class="resource-branch">
    <li v-for="node in nodes" :key="node.uid">
      <div :aria-current="node.uid === uid ? 'true' : undefined" :title="node.uid">
        <span>{{ workloadKinds.find(k => k.path === node.kind)?.label || node.kind }}</span>
        <strong>{{ node.name }}</strong>
        <span class="badge" :class="tone(node.status)">{{ node.status || '未知' }}</span>
      </div>
      <ul v-if="node.containers?.length" class="resource-branch">
        <li v-for="name in node.containers" :key="name"><div><Container :size="14" aria-hidden="true" />{{ name }}</div></li>
      </ul>
      <ResourceBranch v-if="node.children.length" :nodes="node.children" :uid="uid" />
    </li>
  </ul>
</template>
