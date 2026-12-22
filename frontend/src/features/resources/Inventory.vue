<script setup lang="ts">
import { computed } from 'vue'
import type { ResourceMetadata, ResourceViewProps } from './catalog'
import ResourceTable from './ResourceTable.vue'

interface Port {
  name?: string
  port: number
  protocol: string
  target_port?: string
  node_port?: number
}
interface Route {
  host?: string
  path?: string
  path_type?: string
  service?: string
  port?: string
  default?: boolean
}
interface Resource extends ResourceMetadata {
  service_type?: string
  cluster_ips?: string[]
  external_name?: string
  addresses?: string[]
  ports?: Port[]
  ingress_class?: string
  routes?: Route[]
  phase?: string
  storage_class?: string
  access_modes?: string[]
  requested?: string
  capacity?: string
  volume?: string
}

const props = defineProps<ResourceViewProps<Resource>>()
const service = computed(() => props.kind.path === 'services')
const ingress = computed(() => props.kind.path === 'ingresses')
const pvc = computed(() => props.kind.path === 'persistentvolumeclaims')
const columns = computed(() => {
  if (service.value) return ['类型', '集群 IP / 外部名称', '端口']
  if (ingress.value) return ['Ingress Class', '地址', '主机']
  if (pvc.value) return ['状态', '存储类', '申请 / 容量']
  return []
})

function hosts(routes?: Route[]) {
  return [...new Set(routes?.map(r => r.default ? '默认后端' : r.host || '*'))].join('、')
}
</script>

<template>
  <ResourceTable v-bind="props" :columns="columns">
    <template #cells="{item}">
      <template v-if="service">
        <td data-label="类型">{{ item.service_type }}</td>
        <td data-label="集群 IP / 外部名称">{{ item.external_name || item.cluster_ips?.join('、') || '暂无' }}</td>
        <td data-label="端口">{{ item.ports?.map(p => `${p.port}/${p.protocol}`).join('、') || '暂无' }}</td>
      </template>
      <template v-else-if="ingress">
        <td data-label="Ingress Class">{{ item.ingress_class || '未指定' }}</td>
        <td data-label="地址">{{ item.addresses?.join('、') || '暂无' }}</td>
        <td data-label="主机">{{ hosts(item.routes) || '暂无' }}</td>
      </template>
      <template v-else-if="pvc">
        <td data-label="状态"><span class="badge" :class="{success:item.phase === 'Bound', warning:item.phase === 'Pending', error:item.phase === 'Lost'}">{{ item.phase || '未知' }}</span></td>
        <td data-label="存储类">{{ item.storage_class || '未指定' }}</td>
        <td data-label="申请 / 容量">{{ item.requested || '暂无' }} / {{ item.capacity || '暂无' }}</td>
      </template>
    </template>
    <template #detail="{item}">
      <dl>
        <dt>Namespace</dt><dd>{{ namespace }}</dd>
        <dt>UID</dt><dd>{{ item.uid }}</dd>
        <dt>创建时间</dt><dd>{{ item.created }}</dd>
        <template v-if="service">
          <dt>集群 IP</dt><dd>{{ item.cluster_ips?.join('、') || '暂无' }}</dd>
          <template v-if="item.external_name"><dt>外部名称</dt><dd>{{ item.external_name }}</dd></template>
          <dt>外部地址</dt><dd>{{ item.addresses?.join('、') || '暂无' }}</dd>
          <template v-for="(port, i) in item.ports" :key="i">
            <dt>端口</dt>
            <dd>
              <strong v-if="port.name">{{ port.name }}：</strong>{{ port.port }}/{{ port.protocol }}
              <template v-if="port.target_port"> · 目标端口 {{ port.target_port }}</template>
              <template v-if="port.node_port"> · 节点端口 {{ port.node_port }}</template>
            </dd>
          </template>
        </template>
        <template v-else-if="ingress">
          <dt>路由</dt>
          <dd>
            <div v-for="(route, i) in item.routes" :key="i">
              <strong>{{ route.default ? '默认后端' : (route.host || '*') + (route.path || '') }}</strong>
              <template v-if="route.path_type"> ({{ route.path_type }})</template>
              → {{ route.service || '未指定 Service' }}<template v-if="route.port">:{{ route.port }}</template>
            </div>
            <template v-if="!item.routes?.length">暂无</template>
          </dd>
        </template>
        <template v-else-if="pvc">
          <dt>访问模式</dt><dd>{{ item.access_modes?.join('、') || '暂无' }}</dd>
          <dt>申请容量</dt><dd>{{ item.requested || '暂无' }}</dd>
          <dt>实际容量</dt><dd>{{ item.capacity || '暂无' }}</dd>
          <dt>持久卷</dt><dd>{{ item.volume || '暂无' }}</dd>
        </template>
      </dl>
    </template>
  </ResourceTable>
</template>
