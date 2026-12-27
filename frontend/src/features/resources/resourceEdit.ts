import { computed, inject, onBeforeUnmount, provide, reactive, type InjectionKey } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { ApiError, message } from '../../api/client'
import { useSession } from '../../app/session'
import { splitImage } from './workload'

type Values = Record<string,string>
interface Section { key:string; target?:string; values:Values }
interface Live { resourceVersion:string; sections?:Section[] }
interface Change { section:string; values:Values }
interface Diff { section:string; before:Values; after:Values }
interface Preview { plan_id:string; diffs:Diff[]; managers?:string[]; acknowledged?:boolean; image_identity_risk?:boolean; image_risks?:string[]; imageConfirmed?:boolean }
interface Service { name:string; service_type:string; terminating?:boolean; ports?:{port:number;name?:string;protocol:string}[] }
interface EditState {
  live?:Live
  draft:Record<string,Values>
  services:Service[]
  preview?:Preview
  busy:boolean
  stale:boolean
  error:string
}
export const maxReplicas=2147483647
export const fields:Values = {replicas:'期望副本',image:'镜像',IMAGE_NAME:'镜像名称',IMAGE_TAG:'镜像标签',IMAGE_DIGEST:'镜像摘要','requests.cpu':'CPU 请求','requests.memory':'内存请求',
  'limits.cpu':'CPU 限制','limits.memory':'内存限制',port:'服务端口',targetPort:'目标端口',path:'路径',pathType:'路径类型',service:'后端服务',servicePort:'服务端口'}
const editKey:InjectionKey<EditState> = Symbol('resource-edit')
export const useResourceEdit = () => inject(editKey)!

export function createResourceEdit(path:string, namespace:string, ingress:boolean, refresh:()=>void) {
  const session = useSession()
  const signal = session.signal
  const edit = reactive<EditState>({draft:{},services:[],busy:false,stale:false,error:''})
  provide(editKey,edit)
  const changes = computed(() => {
    const result:Change[]=[]
    for (const {key,values} of edit.live?.sections || []) {
      const changed = Object.entries(edit.draft[key]).filter(([k,v])=>values[k]!==v)
      if (!changed.length) continue
      if (key.startsWith('image:')) {
        const {IMAGE_NAME:name,IMAGE_TAG:tag,IMAGE_DIGEST:digest}=edit.draft[key]
        result.push({section:key,values:{image:name+(tag?':'+tag:'')+(digest?'@'+digest:'')}})
      } else result.push({section:key,values:Object.fromEntries(changed)})
    }
    return result
  })
  let mounted=true
  onBeforeUnmount(()=>{mounted=false})
  const leave = () => !edit.busy && (!changes.value.length || window.confirm('放弃尚未保存的修改？'))
  onBeforeRouteUpdate(leave)
  onBeforeRouteLeave(leave)
  function cancel() {
    edit.live=edit.preview=undefined
    edit.draft={}
    edit.error=''
    edit.stale=false
  }
  async function start() {
    if (edit.busy) return
    cancel()
    edit.busy=true
    try {
      const live=await session.api<Live>(path+'/edit')
      if (!mounted || signal.aborted) return
      if (!live.sections?.length) { edit.error='当前配置没有支持修改的项目。'; return }
      for (const s of live.sections) {
        if (s.key.startsWith('image:')) s.values=splitImage(s.values.image)
      }
      edit.draft=Object.fromEntries(live.sections.map(s=>[s.key,{...s.values}]))
      edit.live=live
      if (ingress) session.api<{items:Service[]}>(`/resources/namespaces/${encodeURIComponent(namespace)}/services`)
        .then(data=>{edit.services=data.items.filter(s=>!s.terminating && s.service_type!=='ExternalName')}).catch(()=>{})
    } catch (cause) { edit.error=message(cause) }
    finally { edit.busy=false }
  }
  async function submit() {
    if (!edit.live || edit.busy || edit.stale || !changes.value.length) return
    if (changes.value.length>32) {edit.error='单次最多修改 32 个配置分区。';return}
    const replicas=edit.draft.replicas?.replicas
    if (replicas!==undefined && (!/^\d+$/.test(replicas) || Number(replicas)>maxReplicas)) {
      edit.error=`期望副本数必须是 0 到 ${maxReplicas} 之间的整数。`; return
    }
    for (const {section,values} of changes.value) {
      if (section.startsWith('resources:')) {
        for (const [field,value] of Object.entries(values)) {
          if (!field.endsWith('.cpu') || !value) continue
          const fraction=value.match(/\.(\d*)m?$/)?.[1]?.replace(/0+$/,'') || ''
          if (fraction.length>(value.endsWith('m')?0:3)) {
            edit.error=`${section.slice(10)} 的${fields[field]}最小精度为 1 毫核（0.001 核）。`; return
          }
        }
      }
      if (!section.startsWith('image:')) continue
      const {IMAGE_NAME:name,IMAGE_TAG:tag,IMAGE_DIGEST:digest}=edit.draft[section]
      if (!name || /[\s@]/.test(name) || name.lastIndexOf(':')>name.lastIndexOf('/')) {
        edit.error='IMAGE_NAME 需填写不带标签或摘要的镜像名称。'; return
      }
      if (tag && !/^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$/.test(tag)) {
        edit.error='IMAGE_TAG 需填写有效的镜像标签，不包含冒号。'; return
      }
      if (digest && !/^(sha256:[a-f0-9]{64}|sha384:[a-f0-9]{96}|sha512:[a-f0-9]{128})$/.test(digest)) {
        edit.error=`${section.slice(6)} 的 IMAGE_DIGEST 格式错误，请填写完整摘要，例如 sha256: 后接 64 位小写十六进制字符。`; return
      }
    }
    const plan=edit.preview?.plan_id
    if (plan && edit.preview?.managers?.length && !edit.preview.acknowledged) return
    if (plan && edit.preview?.image_identity_risk && !edit.preview.imageConfirmed) return
    const body={resourceVersion:edit.live.resourceVersion,changes:changes.value,plan_id:plan,
      acknowledge_image_identity:plan && edit.preview?.image_identity_risk && edit.preview.imageConfirmed || undefined,
      acknowledge_overwrite:plan && edit.preview?.acknowledged || undefined}
    edit.busy=true
    edit.error=''
    try {
      if (!plan) {
        const preview=await session.api<Preview>(path+'/changes/preflight',{method:'POST',body})
        if (mounted && !signal.aborted) edit.preview={...preview,acknowledged:false,imageConfirmed:false}
      } else {
        await session.api(path+'/changes/apply',{method:'POST',body})
        if (!mounted || signal.aborted) return
        cancel()
        refresh()
      }
    } catch (cause) {
      edit.error=message(cause)
      edit.stale=!!plan || cause instanceof ApiError && cause.status===409
      edit.preview=undefined
    } finally { edit.busy=false }
  }
  return {edit,start,cancel,submit,changes}
}
