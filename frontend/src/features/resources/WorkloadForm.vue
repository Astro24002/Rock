<script setup lang="ts">
import { computed } from 'vue'
import { Plus, Trash2 } from '@lucide/vue'
import Field from './FormField.vue'
import MapFields from './MapFields.vue'
import { workload, type Manifest, type Fields } from './manifest'

const props = defineProps<{doc:Manifest}>()
const spec = computed(() => workload(props.doc)!)
const pod = computed<Fields>(() => spec.value.template.spec)
const job = computed(() => ['Job','CronJob'].includes(props.doc.kind))
const probes = {readinessProbe:'就绪检查',livenessProbe:'存活检查',startupProbe:'启动检查'}
function addVolume(container:Fields) {
  const volumes = pod.value.volumes ??= []
  let n = volumes.length+1
  while (volumes.some((v:Fields) => v.name === `volume-${n}`)) n++
  const name = `volume-${n}`
  volumes.push({name,emptyDir:{}})
  ;(container.volumeMounts ??= []).push({name,mountPath:`/mnt/${name}`})
}
function removeVolume(name:string) {
  pod.value.volumes = pod.value.volumes.filter((v:Fields) => v.name !== name)
  for (const c of [...(pod.value.containers || []),...(pod.value.initContainers || [])]) {
    if (c.volumeMounts) c.volumeMounts = c.volumeMounts.filter((m:Fields) => m.name !== name)
  }
}
</script>

<template>
  <div class="mf-section">
    <div v-if="job" class="mf-fields">
      <Field :root="spec" path="backoffLimit" label="重试次数" type="number" :min="0" hint="6" />
      <Field :root="spec" path="parallelism" label="并行度" type="number" :min="0" hint="1" />
      <Field :root="pod" path="restartPolicy" label="重启策略" :options="['Never','OnFailure']" required />
    </div>
    <div class="mf-title"><h3>容器配置</h3>
      <button @click="(pod.containers ??= []).push({name:`app-${pod.containers.length+1}`,image:''})"><Plus :size="14" />添加容器</button>
    </div>
    <div v-for="(c,i) in pod.containers" :key="i" class="mf-group">
      <div class="mf-row">
        <Field :root="c" path="name" label="容器名称" required />
        <Field :root="c" class="mf-grow" path="image" label="容器镜像" required hint="repository/image:tag" />
        <button v-if="pod.containers.length > 1" title="移除容器" @click="pod.containers.splice(i,1)"><Trash2 :size="15" /></button>
      </div>
      <div class="mf-row">
        <Field :root="c" path="imagePullPolicy" label="拉取策略" :options="['IfNotPresent','Always','Never']" hint="自动" />
        <button @click="(c.ports ??= []).push({containerPort:8080})"><Plus :size="14" />添加端口</button>
      </div>
      <div v-for="(p,j) in c.ports" :key="j" class="mf-row">
        <Field :root="p" path="containerPort" label="容器端口" type="number" :min="1" :max="65535" required />
        <Field :root="p" path="protocol" label="协议" :options="['TCP','UDP','SCTP']" hint="TCP" />
        <Field :root="p" path="name" label="端口名称" />
        <button title="删除端口" @click="c.ports.splice(j,1)"><Trash2 :size="15" /></button>
      </div>
      <details :open="job">
        <summary>启动命令与参数</summary>
        <div class="mf-fields">
          <Field v-for="key in ['command','args']" :key="key" :root="c" :path="key" :label="`${key}（每行一项）`" type="lines" />
        </div>
      </details>
      <details>
        <summary>环境变量</summary>
        <div v-for="(e,j) in c.env" :key="j" class="mf-row">
          <Field :root="e" path="name" label="变量名" required />
          <Field v-if="!e.valueFrom" :root="e" path="value" label="值" />
          <span v-else>valueFrom</span>
          <button title="删除环境变量" @click="c.env.splice(j,1)"><Trash2 :size="15" /></button>
        </div>
        <button @click="(c.env ??= []).push({name:'',value:''})"><Plus :size="14" />添加环境变量</button>
      </details>
      <details>
        <summary>资源配额</summary>
        <div class="mf-fields">
          <Field :root="c" path="resources.requests.cpu" label="CPU 请求" hint="100m" />
          <Field :root="c" path="resources.requests.memory" label="内存请求" hint="128Mi" />
          <Field :root="c" path="resources.limits.cpu" label="CPU 上限" hint="1" />
          <Field :root="c" path="resources.limits.memory" label="内存上限" hint="512Mi" />
        </div>
      </details>
      <details>
        <summary>存储挂载</summary>
        <div v-for="(m,j) in c.volumeMounts" :key="j" class="mf-row">
          <Field :root="m" path="name" label="卷名" :options="(pod.volumes || []).map((v:Fields)=>v.name)" required />
          <Field :root="m" path="mountPath" label="挂载路径" required />
          <label class="mf-check"><input type="checkbox" v-model="m.readOnly">只读</label>
          <button title="解除挂载" @click="c.volumeMounts.splice(j,1)"><Trash2 :size="15" /></button>
        </div>
        <button @click="addVolume(c)"><Plus :size="14" />新建卷并挂载</button>
        <button v-if="pod.volumes?.length" @click="(c.volumeMounts ??= []).push({name:pod.volumes[0].name,mountPath:''})"><Plus :size="14" />挂载已有卷</button>
      </details>
      <details>
        <summary>健康检查</summary>
        <div v-for="(label,key) in probes" :key="key" class="mf-row">
          <label class="mf-check"><input type="checkbox" :checked="!!c[key]" @change="c[key] ? delete c[key] : c[key] = {httpGet:{path:'/',port:c.ports?.[0]?.containerPort || 8080}}">{{ label }}</label>
          <template v-if="c[key]?.httpGet">
            <Field :root="c[key].httpGet" path="path" label="HTTP 路径" />
            <Field :root="c[key].httpGet" path="port" label="端口" type="port" required />
          </template>
          <Field v-if="c[key]" :root="c[key]" path="periodSeconds" label="间隔（秒）" type="number" :min="1" hint="10" />
        </div>
      </details>
    </div>
    <template v-if="pod.volumes?.length">
      <h3>Pod 存储卷</h3>
      <div v-for="v in pod.volumes" :key="v.name" class="mf-row">
        <span>{{ v.name }}</span>
        <label>来源<select :value="v.configMap ? 'ConfigMap' : 'emptyDir'" @change="v.configMap ? (delete v.configMap,v.emptyDir={}) : (delete v.emptyDir,v.configMap={name:''})">
          <option>emptyDir</option><option>ConfigMap</option>
        </select></label>
        <Field v-if="v.configMap" :root="v.configMap" path="name" label="ConfigMap 名称" required />
        <button title="删除卷及挂载" @click="removeVolume(v.name)"><Trash2 :size="15" /></button>
      </div>
    </template>
    <details>
      <summary>调度配置</summary>
      <MapFields :root="pod" field="nodeSelector" label="节点选择器" />
      <div v-for="(t,i) in pod.tolerations" :key="i" class="mf-row">
        <Field :root="t" path="key" label="键" />
        <Field :root="t" path="operator" label="运算符" :options="['Equal','Exists']" hint="Equal" />
        <Field v-if="t.operator !== 'Exists'" :root="t" path="value" label="值" />
        <Field :root="t" path="effect" label="效果" :options="['NoSchedule','PreferNoSchedule','NoExecute']" />
        <button title="删除容忍" @click="pod.tolerations.splice(i,1)"><Trash2 :size="15" /></button>
      </div>
      <button @click="(pod.tolerations ??= []).push({key:'',operator:'Equal'})"><Plus :size="14" />添加容忍</button>
    </details>
  </div>
</template>
