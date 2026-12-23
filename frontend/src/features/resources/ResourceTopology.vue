<script setup lang="ts">
import { computed } from 'vue'
import { GitBranch, Network, RefreshCw } from '@lucide/vue'
import ResourceSection from './ResourceSection.vue'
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

const props = defineProps<{topology?: Topology; uid: string; overview: boolean; loading?: boolean; error?: string}>()
defineEmits<{load: []}>()
const session = useSession()
const roots = computed(() => {
  const nodes = new Map<string, Branch>()
  for (const node of props.topology?.nodes || []) nodes.set(node.uid, {...node, children:[]})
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
  <div :class="{'resource-topology': !overview}">
    <ResourceSection v-if="!overview && topology" :icon="Network" name="ownerReferences" label="资源归属">
      <ResourceBranch v-if="roots.length" :nodes="roots" :uid="uid" />
      <p v-else>暂无资源节点。</p>
    </ResourceSection>
    <ResourceSection :key="String(overview)" class="resource-delivery" aria-label="Rock 交付关联" :icon="GitBranch"
      :name="overview ? 'Rock Delivery' : 'Applications'" :label="overview ? '交付关联' : '关联应用'">
      <template #actions>
        <button v-if="overview && topology" class="button" title="刷新交付关联" aria-label="刷新交付关联"
          @click="$emit('load')"><RefreshCw :size="15" /></button>
        <button v-else-if="overview && !loading && !error" class="button" @click="$emit('load')">查看关联应用</button>
      </template>
      <p v-if="loading" role="status">{{ overview ? '正在读取交付关联…' : '正在读取拓扑…' }}</p>
      <div v-else-if="error" class="resource-state" role="alert">
        <span>{{ overview ? '交付关联查询失败' : '拓扑查询失败' }}：{{ error }}</span>
        <button class="button" @click="$emit('load')">重试</button>
      </div>
      <p v-else-if="topology && !topology.applications?.length" role="status">暂无可确认的关联应用，可能未绑定或观测已过期。</p>
      <div v-for="(app, i) in topology?.applications" :key="i" class="resource-binding">
        <strong :title="app.application_id">{{ app.application }}</strong>
        <span v-if="app.component">组件 {{ app.component }}</span>
        <span v-if="app.version != null">版本 {{ app.version }}</span>
        <span v-if="app.release_id">发布 ID {{ app.release_id }}</span>
        <a v-if="app.application_id" :href="link('/applications', {releases:app.application_id})">发布版本</a>
        <a v-if="app.binding_id" :href="link('/runtime', {binding:app.binding_id})">运行环境</a>
      </div>
    </ResourceSection>
  </div>
</template>
