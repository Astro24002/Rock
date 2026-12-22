<script setup lang="ts">
import { computed } from 'vue'
import type { ResourceViewProps } from './catalog'
import { matches, tone, type Workload } from './workload'
import ResourceTable from './ResourceTable.vue'
import WorkloadDetail from './WorkloadDetail.vue'

const props = defineProps<ResourceViewProps<Workload>>()
const pod = computed(() => props.kind.path === 'pods')
const cron = computed(() => props.kind.path === 'cronjobs')
const progress = computed(() => cron.value ? '调度表达式' : props.kind.path === 'jobs' ? '已完成' : '就绪')
const columns = computed(() => pod.value ? ['状态', progress.value, '重启', '节点'] : ['状态', progress.value, '容器镜像'])
</script>

<template>
  <ResourceTable v-bind="props" class="workload-list" :columns="columns" :matches="matches"
    :status-of="w => w.status" placeholder="搜索名称、镜像、容器或原因">
    <template #cells="{item:w}">
      <td data-label="状态"><span class="badge" :class="tone(w.status)">{{ w.status }}</span><small v-if="w.reason">{{ w.reason }}</small></td>
      <td :data-label="progress">{{ cron ? w.schedule : `${w.ready} / ${w.desired}` }}</td>
      <td v-if="pod" data-label="重启">{{ w.restarts }}</td>
      <td :data-label="pod ? '节点' : '容器镜像'">
        <template v-if="pod">{{ w.node || '未分配' }}</template>
        <template v-else>{{ w.containers.filter(c => !c.init).map(c => c.image).join('、') || '暂无' }}</template>
      </td>
    </template>
    <template #detail="{item}">
      <WorkloadDetail :item="item" :pod="pod" :namespace="namespace" />
    </template>
  </ResourceTable>
</template>
