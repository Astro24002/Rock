<script lang="ts">
// Keys are case-sensitive API values. Never infer a value from its description.
const descriptions: Record<string,string> = {
  Running:'运行中', Pending:'等待中', Succeeded:'已成功', Failed:'失败', Unknown:'未知',
  Completed:'已完成', Complete:'已完成', Terminating:'终止中', Suspended:'已暂停', Scheduled:'已调度',
  Ready:'就绪', NotReady:'未就绪', Idle:'空闲', True:'是', False:'否',
  ContainersReady:'容器就绪', Initialized:'初始化完成', PodScheduled:'已调度', PodReadyToStartContainers:'容器启动条件就绪',
  DisruptionTarget:'即将中断', Available:'可用', Progressing:'推进中', ReplicaFailure:'副本异常',
  FailureTarget:'满足失败条件', SuccessCriteriaMet:'满足成功条件',
  CrashLoopBackOff:'反复崩溃，延迟重启', OOMKilled:'内存不足被终止', Error:'错误', BackOff:'退避重试',
  ErrImagePull:'镜像拉取失败', ImagePullBackOff:'延迟拉取镜像', ContainerCreating:'容器创建中',
  CreateContainerConfigError:'容器配置错误', PodInitializing:'初始化中', Evicted:'已驱逐',
  Unschedulable:'无法调度', ContainersNotReady:'容器未就绪', ContainersNotInitialized:'容器未初始化',
  PodCompleted:'Pod 已完成', PodFailed:'Pod 失败', MinimumReplicasAvailable:'达到最小可用副本数',
  MinimumReplicasUnavailable:'未达到最小可用副本数', NewReplicaSetAvailable:'新副本集可用',
  NewReplicaSetCreated:'已创建新副本集', ReplicaSetUpdated:'副本集已更新', ProgressDeadlineExceeded:'进度超时',
  FailedCreate:'创建失败', FailedDelete:'删除失败', BackoffLimitExceeded:'超过重试上限', DeadlineExceeded:'超时',
  Bound:'已绑定', Lost:'已丢失', Warning:'警告', Normal:'正常', Started:'已启动', Pulled:'已拉取镜像',
  RollingUpdate:'滚动更新', Recreate:'重新创建', OnDelete:'删除后更新',
  Always:'始终', Never:'从不', OnFailure:'失败时', IfNotPresent:'本地不存在时',
  Guaranteed:'保障型', Burstable:'可突发', BestEffort:'尽力而为',
  Allow:'允许并发', Forbid:'禁止并发', Replace:'替换上次任务',
  ClusterFirst:'集群优先', ClusterFirstWithHostNet:'主机网络下集群优先', Default:'沿用节点配置', None:'无',
}
</script>

<script setup lang="ts">
import { computed } from 'vue'
const props = defineProps<{value:string; compact?:boolean}>()
const description = computed(() => Object.hasOwn(descriptions, props.value) ? descriptions[props.value] : '')
</script>

<template>
  <span :title="compact ? description : undefined"><span class="kube-value">{{ value }}</span><span v-if="description && !compact" class="resource-gloss">（{{ description }}）</span></span>
</template>
