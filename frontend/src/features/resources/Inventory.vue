<script setup lang="ts">
import { computed } from 'vue'
import { Activity, Settings2, Tags } from '@lucide/vue'
import type { ResourceMetadata, ResourceViewProps } from './catalog'
import ResourceTable from './ResourceTable.vue'
import ResourceFact from './ResourceFact.vue'
import ResourceSection from './ResourceSection.vue'
import NetworkFields from './NetworkFields.vue'
import KubeValue from './KubeValue.vue'
import { localTime } from './workloadDetails'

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
  ip_families?: string[]
  session_affinity?: string
  internal_traffic_policy?: string
  external_traffic_policy?: string
  cluster_ips?: string[]
  external_name?: string
  addresses?: string[]
  ports?: Port[]
  ingress_class?: string
  tls_hosts?: string[]
  routes?: Route[]
  phase?: string
  storage_class?: string
  access_modes?: string[]
  requested?: string
  capacity?: string
  volume?: string
  volume_mode?: string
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
  <ResourceTable v-bind="props" :columns="columns" :status-of="pvc ? item => item.phase || '未知' : undefined">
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
      <ResourceSection :icon="Tags" name="Metadata" label="元数据">
        <dl class="resource-facts">
          <ResourceFact field="namespace" label="命名空间">{{ namespace }}</ResourceFact>
          <ResourceFact field="creationTimestamp" label="创建时间">{{ localTime(item.created) }}</ResourceFact>
          <ResourceFact field="uid" label="唯一标识">{{ item.uid }}</ResourceFact>
        </dl>
      </ResourceSection>
      <ResourceSection v-if="service || ingress || pvc" :icon="Activity" name="Status" label="状态">
        <dl class="resource-facts">
          <template v-if="pvc">
            <ResourceFact field="phase" label="阶段"><KubeValue :value="item.phase || '未知'" /></ResourceFact>
            <ResourceFact field="capacity.storage" label="实际容量">{{ item.capacity || '暂无' }}</ResourceFact>
          </template>
          <ResourceFact v-else-if="service" field="EXTERNAL-IP" label="外部地址">{{ item.addresses?.join('、') || '暂无' }}</ResourceFact>
          <ResourceFact v-else field="loadBalancer.ingress" label="地址">{{ item.addresses?.join('、') || '暂无' }}</ResourceFact>
        </dl>
      </ResourceSection>
      <ResourceSection v-if="service || ingress || pvc" :icon="Settings2" name="Spec" label="配置">
        <dl class="resource-facts">
          <template v-if="service">
            <ResourceFact field="type" label="服务类型">{{ item.service_type }}</ResourceFact>
            <ResourceFact field="clusterIPs" label="集群 IP">{{ item.cluster_ips?.join('、') || '暂无' }}</ResourceFact>
            <ResourceFact v-if="item.ip_families?.length" field="ipFamilies" label="IP 协议族">{{ item.ip_families.join('、') }}</ResourceFact>
            <ResourceFact v-if="item.session_affinity" field="sessionAffinity" label="会话亲和性">{{ item.session_affinity }}</ResourceFact>
            <ResourceFact v-if="item.internal_traffic_policy" field="internalTrafficPolicy" label="内部流量策略">{{ item.internal_traffic_policy }}</ResourceFact>
            <ResourceFact v-if="item.external_traffic_policy" field="externalTrafficPolicy" label="外部流量策略">{{ item.external_traffic_policy }}</ResourceFact>
            <ResourceFact v-if="item.external_name" field="externalName" label="外部名称">{{ item.external_name }}</ResourceFact>
            <NetworkFields service>
            <ResourceFact v-for="(port, i) in item.ports" :key="i" field="ports" label="端口" full>
              <strong v-if="port.name">{{ port.name }}：</strong>{{ port.port }}/{{ port.protocol }}
              <template v-if="port.target_port"> · targetPort（目标端口）{{ port.target_port }}</template>
              <template v-if="port.node_port"> · nodePort（节点端口）{{ port.node_port }}</template>
            </ResourceFact>
            </NetworkFields>
          </template>
          <template v-else-if="ingress">
            <ResourceFact field="ingressClassName" label="入口类">{{ item.ingress_class || '未指定' }}</ResourceFact>
            <ResourceFact field="tls[].hosts" label="TLS 主机">{{ item.tls_hosts?.join('、') || '未指定' }}</ResourceFact>
            <ResourceFact v-if="item.routes?.some(r=>r.default || !r.service)" field="rules" label="其他路由" full>
              <div v-for="(route, i) in item.routes.filter(r=>r.default || !r.service)" :key="i">
                <strong>{{ route.default ? 'defaultBackend（默认后端）' : (route.host || '*') + (route.path || '') }}</strong>
                <template v-if="route.path_type"> ({{ route.path_type }})</template>
                → {{ route.service || '未指定 Service' }}<template v-if="route.port">:{{ route.port }}</template>
              </div>
            </ResourceFact>
            <NetworkFields :service="false">
            <ResourceFact v-if="!item.routes?.length || item.routes.some(r=>!r.default && r.service)" field="rules" label="路由" full>
              <div v-for="(route, i) in item.routes?.filter(r=>!r.default && r.service)" :key="i">
                <strong>{{ (route.host || '*') + (route.path || '') }}</strong>
                <template v-if="route.path_type"> ({{ route.path_type }})</template>
                → {{ route.service }}<template v-if="route.port">:{{ route.port }}</template>
              </div>
              <template v-if="!item.routes?.length">暂无</template>
            </ResourceFact>
            </NetworkFields>
          </template>
          <template v-else-if="pvc">
            <ResourceFact field="storageClassName" label="存储类">{{ item.storage_class || '未指定' }}</ResourceFact>
            <ResourceFact field="volumeMode" label="卷模式">{{ item.volume_mode || '未指定' }}</ResourceFact>
            <ResourceFact field="accessModes" label="访问模式">{{ item.access_modes?.join('、') || '暂无' }}</ResourceFact>
            <ResourceFact field="requests.storage" label="申请容量">{{ item.requested || '暂无' }}</ResourceFact>
            <ResourceFact field="volumeName" label="持久卷" wide>{{ item.volume || '暂无' }}</ResourceFact>
          </template>
        </dl>
      </ResourceSection>
    </template>
  </ResourceTable>
</template>
