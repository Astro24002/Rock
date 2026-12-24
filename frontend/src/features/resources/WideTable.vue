<script setup lang="ts" generic="T extends {uid:string; wide?:WideCell[]; created?:string; status?:string; terminating?:boolean}">
import { ChevronRight, ScrollText } from '@lucide/vue'
import type { ResourceKind, WideCell } from './catalog'
import { useWorkspace } from './workspace'
import { tone } from './workload'

defineProps<{kind:ResourceKind; namespace:string; rows:T[]}>()
const {navigate} = useWorkspace()
const labels:Record<string,string> = {
  NAME:'名称', READY:'就绪', STATUS:'状态', RESTARTS:'重启次数', AGE:'存活时间', IP:'Pod 地址', NODE:'节点',
  'NOMINATED NODE':'提名节点', 'READINESS GATES':'就绪门控', 'UP-TO-DATE':'已更新副本', AVAILABLE:'可用副本',
  CONTAINERS:'容器', IMAGES:'镜像', SELECTOR:'选择器', DESIRED:'期望副本', CURRENT:'当前副本', 'NODE SELECTOR':'节点选择器',
  COMPLETIONS:'完成数', DURATION:'运行时长', SCHEDULE:'调度表达式', TIMEZONE:'时区', SUSPEND:'暂停', ACTIVE:'活跃任务',
  'LAST SCHEDULE':'上次调度', TYPE:'类型', DATA:'数据项数', 'CLUSTER-IP':'集群地址','EXTERNAL-IP':'外部地址',
  'PORT(S)':'端口', CLASS:'入口类', HOSTS:'主机', ADDRESS:'地址', PORTS:'端口', VOLUME:'存储卷', CAPACITY:'容量',
  'ACCESS MODES':'访问模式', STORAGECLASS:'存储类', VOLUMEATTRIBUTESCLASS:'卷属性类', VOLUMEMODE:'卷模式',
  'LAST SEEN':'最近发生', REASON:'原因', OBJECT:'对象', SUBOBJECT:'子对象', SOURCE:'来源', MESSAGE:'消息',
  'FIRST SEEN':'首次发生', COUNT:'次数',
}
function imageParts(image:string) {
  const i = image.lastIndexOf('/')
  return i === -1 ? ['',image] : [image.slice(0,i),image.slice(i)]
}
</script>

<template>
  <div class="workload-wide">
    <table :class="'list-'+kind.path" :aria-label="kind.path==='events' ? '事件列表' : kind.label+' 列表'">
      <thead><tr>
        <th v-for="{column} in rows[0].wide" :key="column" :data-field="column" :title="labels[column]" scope="col">{{ column }}</th>
        <th v-if="kind.path==='pods'" scope="col" data-field="LOGS" title="日志">LOGS</th>
      </tr></thead>
      <tbody>
        <tr v-for="item in rows" :key="item.uid" class="workload-row">
          <td v-for="{column,value} in item.wide" :key="column" :data-field="column" :data-label="column==='IP' ? 'Pod IP' : labels[column]" :title="value">
            <button v-if="column==='NAME' && kind.path!=='events'" @click="navigate(kind.path,namespace,item.uid)">{{ value }}<span v-if="item.terminating" class="badge warning">Terminating</span></button>
            <slot v-else-if="column==='OBJECT'" name="object" :item="item" :value="value">{{ value }}</slot>
            <span v-else-if="column==='STATUS'" class="resource-dot" :class="tone(item.status || value)">{{ value }}</span>
            <time v-else-if="column==='AGE' && item.created" :datetime="item.created" :title="new Date(item.created).toLocaleString('zh-CN')">{{ value }}</time>
            <div v-else-if="column==='IMAGES'" class="wide-images">
              <span v-for="([prefix,ref],i) in value.split(',').map(imageParts)" :key="i" :class="{'image-short':!prefix}">{{ i ? ',' : '' }}<span v-if="prefix">{{ prefix }}</span><span>{{ ref }}</span></span>
            </div>
            <details v-else-if="column==='MESSAGE'" class="event-message">
              <summary><ChevronRight :size="14" aria-hidden="true" /><span>{{ value }}</span></summary>
            </details>
            <span v-else-if="column==='TYPE' && kind.path==='events'" class="badge" :class="{warning:value==='Warning'}">{{ value }}</span>
            <template v-else>{{ value }}</template>
          </td>
          <td v-if="kind.path==='pods'" data-field="LOGS">
            <button class="log-link" :aria-label="`查看 ${item.wide?.[0].value} 日志`" title="查看日志" @click="navigate(kind.path,namespace,item.uid,true)"><ScrollText :size="15" /></button>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
