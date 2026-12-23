type Quantity = {cpu?:string; memory?:string}
type Termination = {exitCode:number; startedAt?:string; finishedAt?:string}
type Probe = {kind:'startup'|'liveness'|'readiness'; method:string; delay:number; period:number; timeout:number; failures:number}
export interface ContainerDetails {
  name:string
  pull_policy?:string
  ports?:{port:number; protocol:string}[]
  requests?:Quantity
  limits?:Quantity
  probes?:Probe[]
  started?:string
  terminated?:Termination
  previous?:Termination
}

export interface WorkloadDetails {
  generation?:number
  observed_generation?:number
  labels?:Record<string,string>
  host_ip?:string
  qos?:string
  start_time?:string
  restart_policy?:string
  dns_policy?:string
  scheduler?:string
  grace_seconds?:number
  strategy?:string
  max_surge?:string
  max_unavailable?:string
  min_ready_seconds?:number
  deadline_seconds?:number
  revision_history_limit?:number
  replicas?:number
  unavailable?:number
  parallelism?:number
  backoff_limit?:number
  failed?:number
  completion_time?:string
  concurrency_policy?:string
  time_zone?:string
  last_schedule?:string
  last_success?:string
  conditions?:{type:string; status:string; reason?:string; changed?:string}[]
  containers?:ContainerDetails[]
}

export function localTime(value?:string) {
  return value && Number.isFinite(Date.parse(value)) ? new Date(value).toLocaleString('zh-CN',{hour12:false}) : '暂无'
}
