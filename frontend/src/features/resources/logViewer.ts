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
