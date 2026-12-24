<script setup lang="ts">
import { computed, shallowRef, watch } from 'vue'
import { Plus, Trash2 } from '@lucide/vue'
import { useSession } from '../../app/session'
import { formKinds, ingressPath, type Fields, type Manifest } from './manifest'
import IngressChoice from './IngressChoice.vue'
import Field from './FormField.vue'
import MapFields from './MapFields.vue'
import WorkloadForm from './WorkloadForm.vue'

const props = defineProps<{doc:Manifest; namespace:string}>()
const emit = defineEmits<{changeKind:[kind:string]}>()
const spec = computed(() => props.doc.spec!)
function changeKind(event:Event) {
  const select = event.target as HTMLSelectElement
  const next = select.value
  select.value = props.doc.kind
  emit('changeKind',next)
}
function rename(event:Event) {
  const doc = props.doc, before = doc.metadata.name, name = (event.target as HTMLInputElement).value
  doc.metadata.name = name
  // Keep generated selectors paired. Explicitly customized labels stay independent.
  const selector = doc.spec?.selector?.matchLabels, labels = doc.spec?.template?.metadata?.labels
  if (selector && labels && selector.app === before && labels.app === before) selector.app = labels.app = name
  if (doc.kind === 'StatefulSet' && doc.spec?.serviceName === before) spec.value.serviceName = name
}
interface Service {name:string; terminating?:boolean; ports?:{name?:string;port:number}[]}
const session = useSession()
const classes = shallowRef<string[]>([]), services = shallowRef<Service[]>([])
const serviceNames = computed(() => services.value.map(s=>s.name).sort())
watch(() => props.namespace, (ns,_,onCleanup) => {
  if (props.doc.kind !== 'Ingress') return
  let current = true
  onCleanup(() => { current = false })
  classes.value = []
  services.value = []
  const base = `/resources/namespaces/${encodeURIComponent(ns)}/`
  // Suggestions are independent and optional: lack of cluster-wide class access
  // must not prevent selecting a namespaced Service or typing a custom value.
  session.api<{items:string[]}>(base+'ingressclasses').then(data => {
    if (current) classes.value = (data.items || []).sort()
  }).catch(() => {})
  session.api<{items:Service[]}>(base+'services').then(data => {
    if (current) services.value = (data.items || []).filter(s=>!s.terminating)
  }).catch(() => {})
}, {immediate:true})
function ports(name?:string) {
  const items = services.value.find(s=>s.name===name)?.ports || []
  return [...new Set(items.flatMap(p => p.name ? [String(p.port), p.name] : [String(p.port)]))]
}
function setService(path:Fields, name:string) {
  const service = (path.backend ??= {}).service ??= {}
  if (service.name !== name) {
    service.name = name
    service.port = {}
  }
}
function setPort(path:Fields, value:string) {
  const service = (path.backend ??= {}).service ??= {}
  service.port = !value ? {} : /^\d+$/.test(value) ? {number:Number(value)} : {name:value}
}
function addPort() {
  const ports = spec.value.ports ??= []
  for (const port of ports) port.name ||= `port-${port.port}`
  let next = 80
  while (ports.some((p:{port:number}) => p.port === next)) next++
  ports.push({name:`port-${next}`,port:next,targetPort:next})
}
</script>

<template>
  <div class="mf-section">
    <div class="mf-fields">
      <label><span>资源类型</span><select aria-label="资源类型" :value="doc.kind" @change="changeKind">
        <option v-for="kind in formKinds" :key="kind" :value="kind">{{ kind === 'PersistentVolumeClaim' ? 'PersistentVolumeClaim (PVC)' : kind }}</option>
      </select></label>
      <label><span>资源名称</span><input required :value="doc.metadata.name" placeholder="metadata.name" @input="rename"></label>
      <Field v-if="['Deployment','StatefulSet'].includes(doc.kind)" :root="spec" path="replicas" label="副本数量" type="number" :min="0" hint="1" />
      <template v-if="doc.kind === 'StatefulSet'">
        <Field :root="spec" path="serviceName" label="关联服务" required />
        <Field :root="spec" path="podManagementPolicy" label="Pod 管理策略" :options="['OrderedReady','Parallel']" hint="OrderedReady" />
      </template>
      <template v-if="doc.kind === 'CronJob'">
        <Field :root="spec" path="schedule" label="定时表达式" required />
        <Field :root="spec" path="concurrencyPolicy" label="并发策略" :options="['Allow','Forbid','Replace']" hint="Allow" />
        <label class="mf-check"><input v-model="spec.suspend" type="checkbox">暂停调度</label>
      </template>
      <template v-if="doc.kind === 'Service'">
        <label>服务类型<select :value="spec.clusterIP === 'None' ? 'None' : 'ClusterIP'" @change="($event.target as HTMLSelectElement).value === 'None' ? spec.clusterIP = 'None' : delete spec.clusterIP">
          <option value="ClusterIP">ClusterIP</option><option value="None">Headless</option>
        </select></label>
      </template>
      <IngressChoice v-if="doc.kind === 'Ingress'" label="Ingress Class" hint="集群默认" :options="classes"
        :model-value="spec.ingressClassName" @update:model-value="value => value ? spec.ingressClassName = value : delete spec.ingressClassName" />
      <label v-if="doc.kind === 'Secret'">Secret 类型<input readonly value="Opaque"></label>
    </div>
    <MapFields :root="doc.metadata" field="labels" label="标签" />
  </div>
  <div v-if="doc.kind === 'ConfigMap' || doc.kind === 'Secret'" class="mf-section">
    <MapFields v-if="doc.kind === 'ConfigMap'" :root="doc" field="data" label="配置项" multiline />
    <template v-else>
      <MapFields :root="doc" field="stringData" label="密钥" secret />
      <MapFields v-if="doc.data" :root="doc" field="data" label="Base64 数据" secret />
    </template>
    <label class="mf-check"><input v-model="doc.immutable" type="checkbox">不可变</label>
  </div>
  <div v-else-if="doc.kind === 'Service'" class="mf-section">
    <MapFields :root="spec" field="selector" label="选择器" />
    <div class="mf-title"><h3>端口映射</h3><button @click="addPort"><Plus :size="14" />添加端口</button></div>
    <div v-for="(port,i) in spec.ports" :key="i" class="mf-row">
      <Field :root="port" path="name" label="名称" :required="spec.ports.length > 1" />
      <Field :root="port" path="port" label="服务端口" type="number" :min="1" :max="65535" required />
      <Field :root="port" path="targetPort" label="目标端口" type="port" />
      <Field :root="port" path="protocol" label="协议" :options="['TCP','UDP','SCTP']" hint="TCP" />
      <button title="删除端口" @click="spec.ports.splice(i,1)"><Trash2 :size="15" /></button>
    </div>
  </div>
  <div v-else-if="doc.kind === 'Ingress'" class="mf-section">
    <div class="mf-title"><h3>路由规则</h3><button @click="(spec.rules ??= []).push({http:{paths:[ingressPath()]}})"><Plus :size="14" />添加规则</button></div>
    <div v-for="(rule,i) in spec.rules" :key="i" class="mf-group">
      <div class="mf-row">
        <Field :root="rule" path="host" label="域名" hint="example.com" />
        <button @click="((rule.http ??= {}).paths ??= []).push(ingressPath())"><Plus :size="14" />添加路径</button>
        <button title="删除规则" @click="spec.rules.splice(i,1)"><Trash2 :size="15" /></button>
      </div>
      <div v-for="(path,j) in rule.http?.paths" :key="j" class="mf-row">
        <Field :root="path" path="path" label="路径" />
        <Field :root="path" path="pathType" label="匹配类型" :options="['Prefix','Exact','ImplementationSpecific']" required />
        <template v-if="!path.backend?.resource">
          <IngressChoice required label="后端服务" hint="选择或输入服务" :options="serviceNames" :model-value="path.backend?.service?.name"
            @update:model-value="setService(path,$event)" />
          <IngressChoice required label="服务端口" hint="端口号或名称" :options="ports(path.backend?.service?.name)"
            :model-value="path.backend?.service?.port?.name ?? path.backend?.service?.port?.number" @update:model-value="setPort(path,$event)" />
        </template>
        <button title="删除路径" @click="rule.http.paths.splice(j,1)"><Trash2 :size="15" /></button>
      </div>
    </div>
  </div>
  <div v-else-if="doc.kind === 'PersistentVolumeClaim'" class="mf-section">
    <h3>存储配置</h3>
    <div class="mf-fields">
      <Field :root="spec" path="storageClassName" label="StorageClass" hint="集群默认" />
      <Field :root="spec" path="resources.requests.storage" label="申请容量" required hint="1Gi" />
      <Field :root="spec" path="volumeMode" label="卷模式" :options="['Filesystem','Block']" hint="Filesystem" />
    </div>
    <h3>访问模式</h3>
    <div class="mf-checks">
      <label v-for="mode in ['ReadWriteOnce','ReadOnlyMany','ReadWriteMany','ReadWriteOncePod']" :key="mode" class="mf-check">
        <input type="checkbox" :checked="spec.accessModes?.includes(mode)" @change="spec.accessModes = ($event.target as HTMLInputElement).checked ? [...(spec.accessModes || []),mode] : spec.accessModes.filter((m:string) => m !== mode)">{{ mode }}
      </label>
    </div>
  </div>
  <WorkloadForm v-else :doc="doc" />
</template>
