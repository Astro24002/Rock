import { parseAllDocuments, stringify } from 'yaml'
import { parser as yaml } from '@lezer/yaml'
import { parser as json } from '@lezer/json'
import { classHighlighter, highlightTree } from '@lezer/highlight'

export type Format = 'YAML' | 'JSON'
// Keep the original, open Kubernetes document. The form edits only the fields it exposes.
export type Fields = Record<string, any>
export type Manifest = Fields & {apiVersion:string; kind:string; metadata:Fields; spec?:Fields}
export const limit = 256 * 1024

export function parse(source: string, format: Format) {
  if (!source.trim()) return {items:[], error:''}
  try {
    if (new Blob([source]).size > limit) throw new Error('清单不能超过 256 KiB。')
    if (format === 'JSON') {
      try { JSON.parse(source) } catch { throw new Error('JSON 语法错误。') }
    }
    const docs = parseAllDocuments(source, {prettyErrors:false, uniqueKeys:true, stringKeys:true})
    const items: Manifest[] = []
    for (const doc of docs) {
      const issue = doc.errors[0] || doc.warnings[0]
      if (issue) {
        const line = source.slice(0,issue.pos[0]).split('\n').length
        throw new Error(`第 ${line} 行：${issue.code === 'DUPLICATE_KEY' ? '字段重复' : '语法或标签错误'}。`)
      }
      let value
      try {
        value = doc.toJS({maxAliasCount:0, reviver:(_, v) => {
          if (typeof v === 'number' && (!Number.isFinite(v) || (Number.isInteger(v) && !Number.isSafeInteger(v))))
            throw new RangeError()
          return v
        }})
      } catch (e) {
        throw new Error(e instanceof RangeError ? '数值超出精确范围，请检查或改用字符串。' : '不支持 YAML 别名。')
      }
      if (Array.isArray(value) && format === 'JSON') items.push(...value)
      else items.push(value)
    }
    if (!items.length || items.length > 10) throw new Error('每次可提交 1 至 10 个资源。')
    return {items, error:''}
  } catch (e) {
    return {items:[],error:e instanceof Error ? e.message : '清单解析失败。'}
  }
}

export function display(items: unknown[], format: Format) {
  return format === 'JSON' ? JSON.stringify(items.length === 1 ? items[0] : items, null, 2)
    : items.map(item => stringify(item, {aliasDuplicateObjects:false, lineWidth:0})).join('---\n')
}

export function highlight(text:string, format:Format) {
  const parts: {text:string; style:string}[] = []
  let start = 0
  if (text.length <= 50000) {
    const tree = (format === 'JSON' ? json : yaml).parse(text)
    highlightTree(tree, classHighlighter, (from,to,style) => {
      if (start < from) parts.push({text:text.slice(start,from),style:''})
      parts.push({text:text.slice(from,to),style})
      start = to
    })
  }
  parts.push({text:text.slice(start) + '\n',style:''})
  return parts
}

export const formKinds = ['Deployment','StatefulSet','DaemonSet','Job','CronJob','Service','Ingress','ConfigMap','Secret','PersistentVolumeClaim']

export function ingressPath() {
  return {path:'/',pathType:'Prefix',backend:{service:{name:'',port:{}}}}
}

export function example(kind:string): Manifest {
  if (kind === 'PersistentVolumeClaim') kind = 'PVC'
  const name = 'demo-' + kind.toLowerCase()
  const labels = {app:name}
  const metadata = {name}
  const container = {name:'app',image:'nginxinc/nginx-unprivileged:stable-alpine',ports:[{containerPort:8080}]}
  const job = {template:{spec:{restartPolicy:'Never',containers:[{name:'task',image:'busybox:1.37',command:['echo','hello']}]}}}
  const core = {apiVersion:'v1',kind,metadata}
  switch (kind) {
    case 'Deployment': case 'StatefulSet': case 'DaemonSet':
      return {...core,apiVersion:'apps/v1',spec:{...(kind === 'StatefulSet' ? {serviceName:name} : {}),
        ...(kind !== 'DaemonSet' ? {replicas:1} : {}),selector:{matchLabels:{...labels}},
        template:{metadata:{labels},spec:{containers:[container]}}}}
    case 'Job': return {...core,apiVersion:'batch/v1',spec:job}
    case 'CronJob': return {...core,apiVersion:'batch/v1',spec:{schedule:'0 0 * * *',suspend:true,jobTemplate:{spec:job}}}
    case 'Service': return {...core,spec:{selector:{app:'demo-deployment'},ports:[{port:80,targetPort:8080}]}}
    case 'Ingress': return {...core,apiVersion:'networking.k8s.io/v1',spec:{rules:[{http:{paths:[ingressPath()]}}]}}
    case 'Secret': return {...core,type:'Opaque',stringData:{}}
    case 'PVC': return {...core,kind:'PersistentVolumeClaim',spec:{accessModes:['ReadWriteOnce'],resources:{requests:{storage:'1Gi'}}}}
    default: return {apiVersion:'v1',kind:'ConfigMap',metadata:{name:'demo-config'},data:{message:'hello'}}
  }
}

export function workload(doc: Manifest): Fields | undefined {
  return doc.kind === 'CronJob' ? doc.spec?.jobTemplate?.spec : doc.spec
}

const object = (value:unknown) => !!value && typeof value === 'object' && !Array.isArray(value)
const objects = (list:unknown) => list === undefined || (Array.isArray(list) && list.every(object))
const optionalMaps = (...values:unknown[]) => values.every(v => v === undefined || object(v))
const strings = (value:unknown) => value === undefined || (Array.isArray(value) && value.every(x => typeof x === 'string'))

// A malformed imported document must stay editable in its original mode, not be rebuilt from defaults.
export function canEdit(doc:Manifest) {
  if (!formKinds.includes(doc?.kind) || !object(doc.metadata) || doc.apiVersion !== example(doc.kind).apiVersion) return false
  if (!optionalMaps(doc.metadata.labels,doc.data,doc.stringData)) return false
  if (doc.kind === 'ConfigMap') return true
  if (doc.kind === 'Secret') return !doc.type || doc.type === 'Opaque'
  const spec = workload(doc)
  if (!spec || !object(spec)) return false
  if (doc.kind === 'PersistentVolumeClaim') return strings(spec.accessModes) && optionalMaps(spec.resources,spec.resources?.requests)
  if (doc.kind === 'Service') return objects(spec.ports) && optionalMaps(spec.selector) &&
    (!spec.type || spec.type === 'ClusterIP') && (!spec.clusterIP || spec.clusterIP === 'None')
  if (doc.kind === 'Ingress') return objects(spec.rules) && (spec.rules || []).every((rule:Fields) =>
    optionalMaps(rule.http) && objects(rule.http?.paths) && (rule.http?.paths || []).every((path:Fields) =>
      optionalMaps(path.backend,path.backend?.service,path.backend?.service?.port)))
  const pod = spec.template?.spec
  return object(pod) && optionalMaps(pod.nodeSelector) && objects(pod.containers) && objects(pod.initContainers) && objects(pod.tolerations) &&
    objects(pod.volumes) && (pod.volumes || []).every((v:Fields) => object(v.emptyDir) || object(v.configMap)) &&
    [...(pod.containers || []),...(pod.initContainers || [])].every((c:Fields) =>
      objects(c.ports) && objects(c.env) && objects(c.volumeMounts) && strings(c.command) && strings(c.args) &&
      optionalMaps(c.resources,c.resources?.requests,c.resources?.limits) &&
      ['startupProbe','livenessProbe','readinessProbe'].every(key => optionalMaps(c[key],c[key]?.httpGet)))
}
