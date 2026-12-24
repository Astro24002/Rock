import { ApiError } from '../../api/client'

export interface LogBatch { logs:string; truncated:boolean }

export function appendLogs(last:LogBatch | undefined, batch:LogBatch, limit:number): LogBatch {
  const rows = (last?.logs && batch.logs ? `${last.logs}\n${batch.logs}` : batch.logs || last?.logs || '').split('\n')
  let start = Math.max(0,rows.length-limit)
  let size = 0
  for (let i = rows.length-1; i >= start; i--) {
    size += rows[i].length+1
    if (size > 2*1024*1024) { start = i+1; break }
  }
  return {logs:rows.slice(start).join('\n'),truncated:batch.truncated || !!last?.truncated || start>0 || rows.length>=limit}
}

// EventSource cannot set the active team header. Rock sends one JSON data line per SSE frame.
export async function followLogs(team:string, path:string, signal:AbortSignal, receive:(frame:LogBatch)=>void) {
  const res = await fetch(`/v1/teams/${encodeURIComponent(team)}${path}`, {
    headers:{Accept:'text/event-stream','X-Active-Team-Id':team}, cache:'no-store', mode:'same-origin',
    signal:AbortSignal.any([signal,AbortSignal.timeout(135000)]),
  })
  if (!res.ok || !res.headers.get('content-type')?.startsWith('text/event-stream')) {
    if (res.status===401) window.dispatchEvent(new Event('rock-session-expired'))
    const payload = await res.json()
    if (!res.ok) throw new ApiError(payload.error?.message || '日志读取失败。',res.status)
    receive(payload.data)
    return
  }
  const reader = res.body!.pipeThrough(new TextDecoderStream()).getReader()
  let buffer = ''
  try {
    while (true) {
      const {done,value} = await reader.read()
      if (done) return
      buffer += value
      let end: number
      while ((end = buffer.indexOf('\n\n')) >= 0) {
        const event = buffer.slice(0,end)
        buffer = buffer.slice(end+2)
        if (!event.startsWith('data:')) continue
        const frame = JSON.parse(event.slice(5))
        if (frame.error) {
          if (frame.error===401) window.dispatchEvent(new Event('rock-session-expired'))
          throw new ApiError(frame.error===503 ? '日志连接中断，请重试。' : '访问权限或资源已变更，请刷新。',frame.error)
        }
        receive(frame)
      }
    }
  } finally { await reader.cancel().catch(()=>{}) }
}

const timestamp = /^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z) /
const severity = /\b(FATAL|PANIC|CRITICAL|ERROR|ERR|WARNING|WARN|INFO|DEBUG|TRACE)\b/i
const aliases: Record<string,string> = {FATAL:'ERROR', PANIC:'ERROR', CRITICAL:'ERROR', ERR:'ERROR', WARNING:'WARN', TRACE:'DEBUG'}
const clock = new Intl.DateTimeFormat('zh-CN',{hour:'2-digit',minute:'2-digit',second:'2-digit',hourCycle:'h23'})

export function parseLine(raw:string, index:number) {
  const stamp = timestamp.exec(raw)?.[1]
  const time = stamp && new Date(stamp)
  const timed = time && Number.isFinite(time.getTime())
  const text = timed ? raw.slice(stamp!.length+1) : raw
  const token = severity.exec(text)?.[0].toUpperCase() || ''
  return {raw, number:index+1, text, level:aliases[token] || token, stamp,
    local:timed ? clock.format(time)+'.'+String(time.getMilliseconds()).padStart(3,'0') : ''}
}

// Literal search only. Bound the number of highlight spans on very long lines.
export function highlight(text:string, keyword:string) {
  if (!keyword) return [text]
  const parts:string[] = []
  const pattern = new RegExp(keyword.replace(/[.*+?^${}()|[\]\\]/g,'\\$&'),'gi')
  let start = 0
  for (const match of text.matchAll(pattern)) {
    parts.push(text.slice(start, match.index), match[0])
    start = match.index + match[0].length
    if (parts.length >= 64) break
  }
  parts.push(text.slice(start))
  return parts
}
