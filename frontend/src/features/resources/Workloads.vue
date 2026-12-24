<script setup lang="ts">
import { computed } from 'vue'
import type { ResourceViewProps } from './catalog'
import { matches, shortImage, statusGroup, statusLabel, tone, type Workload } from './workload'
import ResourceTable from './ResourceTable.vue'

const props = defineProps<ResourceViewProps<Workload>>()
const pod = computed(() => props.kind.path === 'pods')
const cron = computed(() => props.kind.path === 'cronjobs')
const progress = computed(() => cron.value ? '调度表达式' : props.kind.path === 'jobs' ? '已完成' : '就绪')
const deployment = computed(() => props.kind.path === 'deployments')
const columns = computed(() => pod.value ? ['状态', progress.value, '重启次数', 'Pod IP', '节点'] : deployment.value
  ? ['状态', '就绪副本', '已更新', '可用副本', '镜像版本'] : ['状态', progress.value, '容器镜像'])
</script>

<template>
  <ResourceTable v-bind="props" class="workload-list" :columns="columns" :matches="matches"
    :status-of="statusGroup" :placeholder="pod ? '搜索名称、Pod IP、节点或容器' : '搜索名称、镜像、容器或原因'">
    <template #cells="{item:w}">
      <td data-label="状态"><span class="resource-dot" :title="w.status" :class="tone(w.status)">{{ statusLabel(w) }}</span></td>
      <td :data-label="progress">{{ cron ? w.schedule : `${w.ready} / ${w.desired}` }}</td>
      <td v-if="pod" data-label="重启次数" :class="{'restart-alert':w.restarts && !w.ready}">{{ w.restarts }}</td>
      <td v-if="pod" data-label="Pod IP">{{ w.pod_ip || '未分配' }}</td>
      <template v-if="deployment"><td data-label="已更新">{{ w.updated ?? '未知' }}</td><td data-label="可用副本">{{ w.available ?? '未知' }}</td></template>
      <td :data-label="pod ? '节点' : '容器镜像'">
        <template v-if="pod">{{ w.node || '未分配' }}</template>
        <template v-else><div v-for="c in w.containers.filter(c => !c.init)" :key="c.name" :title="c.image">{{ shortImage(c.image) }}</div></template>
      </td>
    </template>
  </ResourceTable>
</template>
