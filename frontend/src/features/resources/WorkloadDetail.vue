<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import { Activity, Box, Boxes, ChevronRight, ListChecks, RefreshCw, ScrollText, Settings2, TriangleAlert } from '@lucide/vue'
import type { ResourceKind } from './catalog'
import type { Topology } from './ResourceTopology.vue'
import { shortImage, statusLabel, tone, type Workload } from './workload'
import { age, useWorkspace } from './workspace'
import { useSession } from '../../app/session'
import { message } from '../../api/client'
import { localTime, type WorkloadDetails } from './workloadDetails'
import ContainerDetails from './ContainerDetails.vue'
import EditField from './EditField.vue'
import ContainerTemplate from './ContainerTemplate.vue'
import ResourceFact from './ResourceFact.vue'
import ResourceSection from './ResourceSection.vue'
import ResourceColumns from './ResourceColumns.vue'
import KubeValue from './KubeValue.vue'

const props = defineProps<{item:Workload; kind:ResourceKind; namespace:string; graph?:Topology; path:string}>()
defineEmits<{logs:[container?:string]}>()
const { navigate } = useWorkspace()
const pod = computed(() => props.kind.path === 'pods')
const deployment = computed(() => props.kind.path === 'deployments')
const containers = computed(() => [...props.item.containers].sort((a,b) => Number(!!a.init) - Number(!!b.init)))
const failing = computed(() => containers.value.find(c => c.state === props.item.reason && c.state) ||
  containers.value.find(c => !c.ready && c.state !== 'Completed'))
const selected = shallowRef(failing.value || containers.value[0])
const session = useSession()
const extra = shallowRef<WorkloadDetails>()
const config = computed(() => extra.value?.containers?.find(c => c.name === selected.value?.name))
const error = ref('')
const pending = ref(false)
async function loadDetails() {
  pending.value = true
  error.value = ''
  try {
    const result = await session.api<{details:WorkloadDetails}>(props.path + '/details')
    extra.value = result.details
  } catch (cause) {
    error.value = message(cause)
  } finally {
    pending.value = false
  }
}
onMounted(loadDetails)
const pods = computed(() => props.graph?.nodes.filter(n => n.kind === 'pods') || [])
const abnormal = computed(() => pods.value.find(n => tone(n.status) === 'error') || pods.value.find(n => n.status === 'Pending'))
const replicas = computed(() => props.graph?.nodes.filter(n => n.kind === 'replicasets').map(n => n.name))
</script>

<template>
  <div v-if="tone(item.status) === 'error' || (item.status === 'Pending' && item.reason)" class="resource-issue" role="status">
    <TriangleAlert :size="16" />
    <template v-if="pod">
      <strong><KubeValue :value="statusLabel(item)" /></strong>
      <span v-if="failing">{{ failing.name }} 已重启 {{ failing.restarts }} 次<template v-if="failing.last_reason">，上次终止原因：<KubeValue :value="failing.last_reason" /></template></span>
      <button v-if="containers.length" @click="$emit('logs', failing?.name)">查看日志 <ChevronRight :size="14" /></button>
    </template>
    <template v-else>
      <strong><KubeValue :value="statusLabel(item)" /></strong>
      <span v-if="item.status === 'NotReady'">{{ item.desired }} 个期望副本中有 {{ item.ready }} 个就绪</span>
      <button v-if="abnormal" @click="navigate('pods', namespace, abnormal.uid)">查看异常 Pod <ChevronRight :size="14" /></button>
    </template>
  </div>
  <p v-if="pending" role="status">正在读取运行配置…</p>
  <div v-else-if="error" role="alert" class="resource-state">运行配置读取失败：{{ error }}<button class="button" @click="loadDetails">重试</button></div>
  <ResourceSection :icon="Activity" name="Status" label="状态">
    <dl class="resource-facts">
      <template v-if="pod">
        <ResourceFact field="phase" label="阶段"><KubeValue v-if="item.phase" :value="item.phase" /><template v-else>暂无</template></ResourceFact>
        <ResourceFact field="READY" label="就绪容器">{{ item.ready }} / {{ item.desired }}</ResourceFact>
        <ResourceFact field="RESTARTS" label="重启次数"><span :class="{'restart-alert':item.restarts && !item.ready}">{{ item.restarts }}</span></ResourceFact>
        <ResourceFact field="nodeName" label="节点">{{ item.node || '未分配' }}</ResourceFact>
        <ResourceFact field="podIP" label="Pod 地址">{{ item.pod_ip || '未分配' }}</ResourceFact>
        <template v-if="extra">
          <ResourceFact field="hostIP" label="节点地址">{{ extra.host_ip || '未分配' }}</ResourceFact>
          <ResourceFact field="qosClass" label="服务质量"><KubeValue :value="extra.qos || '未知'" /></ResourceFact>
          <ResourceFact field="startTime" label="启动时间">{{ localTime(extra.start_time) }}</ResourceFact>
          <ResourceFact field="restartPolicy" label="重启策略"><KubeValue :value="extra.restart_policy || '未指定'" /></ResourceFact>
        </template>
      </template>
      <template v-else-if="kind.path === 'cronjobs'">
        <ResourceFact field="schedule" label="调度表达式">{{ item.schedule }}</ResourceFact>
        <template v-if="extra">
          <ResourceFact field="timeZone" label="时区">{{ extra.time_zone || '控制器本地时区' }}</ResourceFact>
          <ResourceFact field="concurrencyPolicy" label="并发策略"><KubeValue :value="extra.concurrency_policy || '未指定'" /></ResourceFact>
          <ResourceFact field="lastScheduleTime" label="上次调度">{{ localTime(extra.last_schedule) }}</ResourceFact>
          <ResourceFact field="lastSuccessfulTime" label="上次成功">{{ localTime(extra.last_success) }}</ResourceFact>
        </template>
      </template>
      <template v-else-if="kind.path === 'jobs'">
        <ResourceFact field="succeeded / completions" label="已完成">{{ item.ready }} / {{ item.desired }}</ResourceFact>
        <template v-if="extra">
          <ResourceFact field="failed" label="失败 Pod">{{ extra.failed }}</ResourceFact>
          <ResourceFact field="parallelism" label="并行度">{{ extra.parallelism ?? '未指定' }}</ResourceFact>
          <ResourceFact field="backoffLimit" label="重试上限">{{ extra.backoff_limit ?? '未指定' }}</ResourceFact>
          <ResourceFact field="startTime" label="开始时间">{{ localTime(extra.start_time) }}</ResourceFact>
          <ResourceFact field="completionTime" label="完成时间">{{ localTime(extra.completion_time) }}</ResourceFact>
        </template>
      </template>
      <template v-else>
        <ResourceFact v-if="!deployment" :field="kind.path === 'daemonsets' ? 'desiredNumberScheduled' : 'spec.replicas'" label="期望副本">{{ item.desired }}</ResourceFact>
        <ResourceFact v-if="deployment" field="updatedReplicas" label="已更新副本">{{ item.updated ?? '未知' }}</ResourceFact>
        <ResourceFact :field="kind.path === 'daemonsets' ? 'numberReady' : 'readyReplicas'" label="就绪副本">{{ item.ready }} / {{ item.desired }} <progress v-if="item.desired" :value="item.ready" :max="item.desired" /></ResourceFact>
        <template v-if="deployment">
          <ResourceFact field="availableReplicas" label="可用副本">{{ item.available ?? '未知' }}</ResourceFact>
          <template v-if="extra">
            <ResourceFact field="status.replicas" label="当前副本">{{ extra.replicas }}</ResourceFact>
            <ResourceFact field="unavailableReplicas" label="不可用副本">{{ extra.unavailable }}</ResourceFact>
          </template>
        </template>
      </template>
      <ResourceFact v-if="item.reason" field="reason" label="状态原因"><KubeValue :value="item.reason" /></ResourceFact>
    </dl>
  </ResourceSection>
  <ResourceSection v-if="deployment || extra?.strategy || item.strategy" :icon="deployment ? Settings2 : RefreshCw" :name="deployment ? 'Spec' : 'updateStrategy'" :label="deployment ? '部署配置' : '更新策略'">
    <dl class="resource-facts">
      <ResourceFact v-if="deployment" field="spec.replicas" label="期望副本">
        <EditField section="replicas" field="replicas">{{ item.desired }}</EditField>
      </ResourceFact>
      <ResourceFact :field="deployment?'strategy.type':'type'" label="策略类型"><KubeValue :value="extra?.strategy || item.strategy || '未指定'" /></ResourceFact>
      <ResourceFact v-if="extra?.max_surge" field="maxSurge" label="最大额外副本">{{ extra.max_surge }}</ResourceFact>
      <ResourceFact v-if="extra?.max_unavailable" field="maxUnavailable" label="最大不可用副本">{{ extra.max_unavailable }}</ResourceFact>
      <ResourceFact v-if="extra?.min_ready_seconds != null" field="minReadySeconds" label="最短就绪时间">{{ extra.min_ready_seconds }}s</ResourceFact>
      <ResourceFact v-if="extra?.deadline_seconds != null" field="progressDeadlineSeconds" label="进度超时">{{ extra.deadline_seconds }}s</ResourceFact>
      <ResourceFact v-if="extra?.revision_history_limit != null" field="revisionHistoryLimit" label="历史版本上限">{{ extra.revision_history_limit }}</ResourceFact>
    </dl>
  </ResourceSection>
  <ResourceSection v-if="pod" :icon="Boxes" name="Containers" label="容器" :count="containers.length">
    <table aria-label="容器" class="container-list">
      <ResourceColumns :columns="[['NAME','名称'],['STATUS','状态'],['READY','就绪'],['RESTARTS','重启次数'],['IMAGE','镜像'],['LOGS','日志']]" />
      <tbody>
        <tr v-for="c in containers" :key="c.name" class="workload-row" :class="{'container-selected':selected === c}">
          <td><button :aria-pressed="selected === c" @click="selected = c">{{ c.name }} <span v-if="c.init" class="badge">Init（初始化）</span></button></td>
          <td><span class="resource-dot" :class="c.state === 'Completed' ? '' : c.ready ? 'success' : 'error'"><KubeValue :value="c.state || '未知'" /></span></td>
          <td>{{ c.ready }}<span class="resource-gloss">（<span>{{ c.ready ? '已就绪' : '未就绪' }}</span>）</span></td>
          <td>{{ c.restarts }}</td><td :title="c.image">{{ shortImage(c.image) }}</td>
          <td><button class="log-link" title="查看日志" :aria-label="`查看 ${c.name} 日志`" @click="$emit('logs', c.name)"><ScrollText :size="15" /></button></td>
        </tr>
      </tbody>
    </table>
  </ResourceSection>
  <template v-else>
    <ResourceSection v-if="graph" :icon="Boxes" name="Pods" label="关联实例" :count="pods.length">
      <p v-if="!pods.length">暂无关联 Pod。</p>
      <div v-else class="related-pods">
        <table class="list-pods" aria-label="关联 Pods">
          <ResourceColumns :columns="[['NAME','名称'],['READY','就绪'],['STATUS','状态'],['RESTARTS','重启次数'],['AGE','存活时间'],['POD IP','Pod 地址'],['NODE','节点'],['LOGS','日志']]" />
          <tbody>
            <tr v-for="p in pods" :key="p.uid" class="workload-row">
              <td><button @click="navigate('pods', namespace, p.uid)">{{ p.name }}</button></td>
              <td>{{ p.pod ? `${p.pod.ready}/${p.pod.desired}` : '未知' }}</td>
              <td><span class="resource-dot" :class="tone(p.status)"><KubeValue compact :value="p.pod?.reason || p.pod?.phase || p.status" /></span></td>
              <td :class="{'restart-alert':p.pod?.restarts && !p.pod.ready}">{{ p.pod?.restarts ?? '未知' }}</td>
              <td><time v-if="p.pod" :datetime="p.pod.created" :title="new Date(p.pod.created).toLocaleString('zh-CN')">{{ age(p.pod.created) }}</time></td>
              <td data-label="Pod IP">{{ p.pod?.pod_ip || '未分配' }}</td>
              <td>{{ p.pod?.node || '未分配' }}</td>
              <td><button class="log-link" title="查看日志" :aria-label="`查看 ${p.name} 日志`" @click="navigate('pods', namespace, p.uid, true)"><ScrollText :size="15" /></button></td>
            </tr>
          </tbody>
        </table>
      </div>
    </ResourceSection>
    <ResourceSection :icon="Boxes" name="Containers" label="容器模板" :count="containers.length">
      <table class="template-list" aria-label="容器模板">
        <ResourceColumns :columns="[['NAME','容器名称'],['IMAGE_NAME','镜像名称'],['IMAGE_TAG','标签'],['IMAGE_DIGEST','摘要']]" />
        <ContainerTemplate v-for="c in containers" :key="c.name" :container="c" :selected="selected === c" @select="selected = c" />
      </table>
    </ResourceSection>
  </template>
  <ResourceSection v-if="selected && (pod || config)" :icon="Box" name="Container" label="容器详情" :context="selected.name">
    <dl class="resource-facts container-resources">
      <template v-if="pod">
        <ResourceFact field="image" label="期望镜像" :wide="selected.image.length > 32">{{ selected.image }}</ResourceFact>
        <ResourceFact field="imageID" label="实际镜像 ID" :full="(selected.image_id?.length || 0) > 64">{{ selected.image_id || '暂无' }}</ResourceFact>
      </template>
      <template v-if="config">
        <ResourceFact field="imagePullPolicy" label="拉取策略"><KubeValue :value="config.pull_policy || '未指定'" /></ResourceFact>
        <ResourceFact field="ports" label="声明端口">{{ config.ports?.map(p => `${p.port}/${p.protocol}`).join('、') || '未声明' }}</ResourceFact>
        <ResourceFact v-if="config.started || config.terminated?.startedAt" field="startedAt" label="容器启动">{{ localTime(config.started || config.terminated?.startedAt) }}</ResourceFact>
        <template v-if="config.terminated">
          <ResourceFact field="exitCode" label="退出码">{{ config.terminated.exitCode }}</ResourceFact>
          <ResourceFact field="finishedAt" label="终止时间">{{ localTime(config.terminated.finishedAt) }}</ResourceFact>
        </template>
      </template>
      <ResourceFact v-if="pod" field="lastState.terminated.reason" label="上次终止原因"><KubeValue :value="selected.last_reason || '暂无'" /></ResourceFact>
      <template v-if="config?.previous">
        <ResourceFact field="lastState.terminated.exitCode" label="上次退出码">{{ config.previous.exitCode }}</ResourceFact>
        <ResourceFact field="lastState.terminated.finishedAt" label="上次终止">{{ localTime(config.previous.finishedAt) }}</ResourceFact>
      </template>
    </dl>
    <ContainerDetails v-if="config" :info="config" />
  </ResourceSection>
  <ResourceSection v-if="extra?.conditions?.length" :icon="ListChecks" name="Conditions" label="状态条件" :count="extra.conditions.length">
    <table aria-label="状态条件" class="condition-list">
      <ResourceColumns :columns="[['TYPE','类型'],['STATUS','状态'],['REASON','原因'],['lastTransitionTime','最后变化']]" />
      <tbody><tr v-for="c in extra.conditions" :key="c.type">
        <td><KubeValue :value="c.type" /></td><td><span class="badge"><KubeValue :value="c.status" /></span></td><td><KubeValue :value="c.reason || '-'" /></td><td>{{ localTime(c.changed) }}</td>
      </tr></tbody>
    </table>
  </ResourceSection>
  <ResourceSection :icon="Settings2" :name="pod ? 'Spec & Metadata' : 'Template & Metadata'" :label="pod ? '调度与标识' : 'Pod 模板与标识'">
    <dl class="resource-facts">
      <template v-if="extra">
        <ResourceFact field="schedulerName" label="调度器">{{ extra.scheduler || '未指定' }}</ResourceFact>
        <ResourceFact field="dnsPolicy" label="DNS 策略"><KubeValue :value="extra.dns_policy || '未指定'" /></ResourceFact>
        <ResourceFact v-if="extra.grace_seconds != null" field="terminationGracePeriodSeconds" label="终止宽限期">{{ extra.grace_seconds }}s</ResourceFact>
        <ResourceFact v-if="!pod" field="restartPolicy" label="重启策略"><KubeValue :value="extra.restart_policy || '未指定'" /></ResourceFact>
        <ResourceFact v-if="extra.generation" field="generation" label="配置代次">{{ extra.generation }}</ResourceFact>
        <ResourceFact v-if="extra.observed_generation" field="observedGeneration" label="已观测代次">{{ extra.observed_generation }}</ResourceFact>
      </template>
      <ResourceFact v-if="replicas?.length && !pod" field="ReplicaSet" label="副本集">{{ replicas.join('、') }}</ResourceFact>
      <ResourceFact v-if="item.owner" field="ownerReferences" label="所属资源" :wide="item.owner.length > 32">{{ item.owner }}</ResourceFact>
      <ResourceFact field="uid" label="唯一标识" wide>{{ item.uid }}</ResourceFact>
    </dl>
    <div v-if="extra?.labels" class="workload-labels">labels（标签）<span v-for="(value, key) in extra.labels" :key="key">{{ key }}={{ value }}</span></div>
  </ResourceSection>
</template>
