<script setup lang="ts">
import type { ContainerDetails } from './workloadDetails'
import ResourceFact from './ResourceFact.vue'
import ResourceColumns from './ResourceColumns.vue'
import ResourceSection from './ResourceSection.vue'
import EditField from './EditField.vue'
import { fields } from './resourceEdit'

defineProps<{info: ContainerDetails}>()
const probes = {startup:'启动', readiness:'就绪', liveness:'存活'}
const limits = [['requests','cpu'],['requests','memory'],['limits','cpu'],['limits','memory']] as const
</script>

<template>
  <ResourceSection sub name="Resources" label="资源请求与限制">
    <dl class="resource-facts resource-limits">
      <ResourceFact v-for="[group,key] in limits" :key="group+key" :field="group+'.'+key" :label="fields[group+'.'+key]">
        <EditField :section="'resources:'+info.name" :field="group+'.'+key">{{ info[group]?.[key] || '未设置' }}</EditField>
      </ResourceFact>
    </dl>
  </ResourceSection>
  <ResourceSection v-if="info.probes?.length" sub name="Probes" label="健康检查">
    <table class="probe-list" :aria-label="info.name + ' 健康检查'">
      <ResourceColumns :columns="[['PROBE','探针'],['METHOD','方式'],['initialDelaySeconds','初始延迟'],['periodSeconds','周期'],['timeoutSeconds','超时'],['failureThreshold','失败阈值']]" />
      <tbody><tr v-for="p in info.probes" :key="p.kind">
        <td>{{ p.kind }}Probe<span class="resource-gloss">（{{ probes[p.kind] }}）</span></td><td>{{ p.method }}</td><td>{{ p.delay }}s</td><td>{{ p.period }}s</td><td>{{ p.timeout }}s</td><td>{{ p.failures }}</td>
      </tr></tbody>
    </table>
  </ResourceSection>
</template>
