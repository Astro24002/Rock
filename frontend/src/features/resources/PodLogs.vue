<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { ArrowDown, ArrowDownToLine, ArrowUpToLine, ChevronDown, ChevronUp, Clock3, Copy, Download, ListFilter,
  Maximize2, Minimize2, RefreshCw, Search, WrapText } from '@lucide/vue'
import { ApiError, message } from '../../api/client'
import { useSession } from '../../app/session'
import { copyText } from '../../app/clipboard'
import { appendLogs, followLogs, highlight, parseLine, type LogBatch } from './logViewer'
import type { Workload } from './workload'

const props = defineProps<{name:string; path:string; containers:Workload['containers']; container:string}>()
const emit = defineEmits<{revoked:[]}>()
const session = useSession()
const dialog = ref<HTMLDialogElement>()
const output = ref<HTMLElement>()
const search = ref<HTMLInputElement>()
const expanded = ref(false), wrap = ref(true), timestamps = ref(true)
const container = ref(props.container), previous = ref(false), since = ref(0), tail = ref(200)
const ranges = new Map([[300,'5m'],[900,'15m'],[3600,'1h'],[21600,'6h'],[86400,'24h']])
const result = shallowRef<LogBatch>()
const latest = shallowRef<LogBatch>()
const pending = computed(() => !!latest.value && latest.value.logs !== result.value?.logs)
const loading = ref(false), error = ref(''), updated = ref('')
const visible = ref(!document.hidden), atEnd = ref(true)
const keyword = ref(''), level = ref(''), onlyMatches = ref(false), current = ref(0)
const running = computed(() => !previous.value && visible.value && atEnd.value && !keyword.value && !level.value)
const lines = computed(() => result.value?.logs ? result.value.logs.split('\n').map(parseLine) : [])
const filtered = computed(() => lines.value.filter(line => !level.value || line.level === level.value)
  .map(line => ({...line, parts:highlight(line.text,keyword.value)})))
const hits = computed(() => filtered.value.filter(line => line.parts.length > 1))
const rows = computed(() => onlyMatches.value && keyword.value ? hits.value : filtered.value)
const selected = computed(() => hits.value[current.value]?.number)
const notice = ref('')
let noticeTimer = 0, reconnect = 0
let connection:AbortController | undefined

function stop() {
  connection?.abort()
  clearTimeout(reconnect)
  loading.value = false
}

function visibility() { visible.value = !document.hidden }
document.addEventListener('visibilitychange',visibility)
onBeforeUnmount(() => {
  stop()
  clearTimeout(noticeTimer)
  document.removeEventListener('visibilitychange',visibility)
})

function onScroll() {
  const el = output.value
  if (el) atEnd.value = el.scrollHeight - el.clientHeight - el.scrollTop < 4
}
function jump(end:boolean) {
  const el = output.value
  if (el) el.scrollTop = end ? el.scrollHeight : 0
  onScroll()
}
async function resume() {
  keyword.value = level.value = ''
  onlyMatches.value = false
  atEnd.value = true
  result.value = latest.value
  await nextTick()
  jump(true)
}
function locate(step = 0) {
  if (!hits.value.length) return
  current.value = (current.value + step + hits.value.length) % hits.value.length
  const el = output.value
  const row = el?.querySelector<HTMLElement>(`[data-line="${selected.value}"]`)
  if (!el || !row) return
  el.scrollTop = row.offsetTop - el.clientHeight/2 + 12
  if (!wrap.value) el.scrollLeft = Math.max(0,(row.querySelector('mark')?.offsetLeft || 0) - el.clientWidth/2)
  onScroll()
}
watch([keyword, level, onlyMatches, result], async () => {
  current.value = 0
  await nextTick()
  if (keyword.value) locate()
  else jump(true)
})

watch(running, active => {
  if (active && latest.value) result.value = latest.value
})

async function read() {
  stop()
  if (!session.team || !visible.value) return
  connection = new AbortController()
  const signal = AbortSignal.any([session.signal,connection.signal])
  const params = new URLSearchParams()
  if (previous.value) params.set('previous','true')
  if (since.value) params.set('sinceSeconds',String(since.value))
  params.set('tailLines',String(tail.value))
  const path = `${props.path}/logs/${encodeURIComponent(container.value)}?${params}`
  loading.value = true
  error.value = ''
  try {
    let windowData:LogBatch | undefined
    const receive = (data:LogBatch) => {
      if (signal.aborted || (windowData && !data.logs)) return
      loading.value = false
      windowData = appendLogs(windowData,data,tail.value)
      updated.value = new Date().toLocaleTimeString('zh-CN')
      if (windowData.logs === latest.value?.logs && windowData.truncated === latest.value.truncated) return
      latest.value = windowData
      if (!result.value || previous.value || running.value) result.value = windowData
    }
    if (previous.value) receive(await session.api<LogBatch>(path))
    else {
      await followLogs(session.team.team_id,path,signal,receive)
      if (!signal.aborted) reconnect = window.setTimeout(read,5000)
    }
  } catch (e) {
    if (signal.aborted) return
    result.value = latest.value = undefined
    updated.value = ''
    error.value = e instanceof ApiError ? message(e) : '日志连接中断，请重试。'
    if (e instanceof ApiError && [401,403,409].includes(e.status)) emit('revoked')
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
watch(container, () => { previous.value = false })
watch([() => props.path,container, previous, since, tail], () => {
  result.value = latest.value = undefined
  notice.value = updated.value = ''
  atEnd.value = true
  read()
}, {immediate:true})
watch(visible, active => {
  if (!active) stop()
  else if (!previous.value || !result.value) read()
})

async function resize(full:boolean, wrapped:boolean) {
  const el = output.value
  const range = el ? el.scrollHeight-el.clientHeight : 0
  const ratio = range > 0 ? el!.scrollTop / range : 1
  const moving = expanded.value !== full
  expanded.value = full
  wrap.value = wrapped
  await nextTick()
  if (moving) {
    if (full) dialog.value?.showModal()
    else dialog.value?.close()
  }
  if (el) {
    el.scrollTop = ratio * (el.scrollHeight-el.clientHeight)
    onScroll()
    if (moving) el.focus({preventScroll:true})
  }
}

const exportText = computed(() => rows.value.map(row => timestamps.value ? row.raw : row.text).join('\n'))
async function copy() {
  try {
    await copyText(exportText.value, expanded.value ? dialog.value : undefined)
    notice.value = '已复制'
  } catch { notice.value = '复制失败，请手动选取' }
  clearTimeout(noticeTimer)
  noticeTimer = window.setTimeout(() => { notice.value = '' },2500)
}
function download() {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([exportText.value+'\n'],{type:'text/plain;charset=utf-8'}))
  link.download = `${props.name}-${container.value}${previous.value ? '-previous' : ''}-${Date.now()}.log`
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href),1000)
}
</script>

<template>
  <dialog ref="dialog" class="log-dialog" aria-label="Pod 日志" @cancel.prevent="resize(false,wrap)" />
  <Teleport :to="dialog || 'body'" :disabled="!expanded">
    <div class="pod-log" @keydown.ctrl.f.prevent="search?.select()" @keydown.meta.f.prevent="search?.select()">
      <strong v-if="expanded">{{ name }}</strong>
      <header class="log-source">
        <label>容器<select v-model="container" aria-label="日志容器" :title="container">
          <option v-for="c in containers" :key="c.name" :value="c.name">{{ c.name }}{{ c.init ? '（初始化）' : '' }}</option>
        </select></label>
        <select v-model="previous" aria-label="容器实例">
          <option :value="false">当前实例</option><option :value="true">上一次实例</option>
        </select>
        <select v-model="tail" aria-label="日志行数">
          <option v-for="n in [200,500,1000,2000,5000]" :key="n" :value="n">末 {{ n }} 行</option>
        </select>
        <select v-model="since" aria-label="日志时间范围">
          <option :value="0">不限时间</option>
          <option v-for="[value,label] in ranges" :key="value" :value="value">最近 {{ label }}</option>
        </select>
        <div>
          <button aria-label="刷新日志" title="刷新日志" :disabled="loading" @click="read()"><RefreshCw :size="16" /></button>
          <button :aria-label="expanded ? '还原日志' : '放大日志'" :title="expanded ? '还原日志' : '放大日志'" @click="resize(!expanded,wrap)">
            <component :is="expanded ? Minimize2 : Maximize2" :size="16" />
          </button>
        </div>
      </header>
      <section class="log-console" aria-label="容器日志查看器">
        <div class="log-actions">
          <div class="log-find">
            <Search :size="15" />
            <input ref="search" type="search" v-model="keyword" aria-label="搜索日志" placeholder="搜索日志" maxlength="180"
              @keydown.enter.prevent="locate($event.shiftKey ? -1 : 1)" @keydown.esc.stop.prevent="keyword = ''">
            <span v-if="keyword">{{ hits.length ? current+1 : 0 }}/{{ hits.length }}</span>
            <button title="上一个匹配行" aria-label="上一个匹配行" :disabled="!hits.length" @click="locate(-1)"><ChevronUp :size="15" /></button>
            <button title="下一个匹配行" aria-label="下一个匹配行" :disabled="!hits.length" @click="locate(1)"><ChevronDown :size="15" /></button>
          </div>
          <button title="只显示匹配行" aria-label="只显示匹配行" :aria-pressed="onlyMatches" :disabled="!keyword" @click="onlyMatches = !onlyMatches"><ListFilter :size="17" /></button>
          <select v-model="level" aria-label="日志级别">
            <option value="">全部级别</option><option v-for="l in ['ERROR','WARN','INFO','DEBUG']" :key="l">{{ l }}</option>
          </select>
          <button title="显示时间戳" aria-label="显示时间戳" :aria-pressed="timestamps" @click="timestamps = !timestamps"><Clock3 :size="16" /></button>
          <button aria-label="自动换行" title="自动换行" :aria-pressed="wrap" @click="resize(expanded,!wrap)"><WrapText :size="17" /></button>
          <button title="复制显示的日志" aria-label="复制显示的日志" :disabled="!rows.length" @click="copy"><Copy :size="15" /></button>
          <button title="下载显示的日志" aria-label="下载显示的日志" :disabled="!rows.length" @click="download"><Download :size="16" /></button>
        </div>
        <div v-if="error" role="alert" class="log-message">{{ error }}<button @click="read()">重试</button></div>
        <p v-else-if="loading && !result" class="log-message" role="status">正在读取日志…</p>
        <pre v-else-if="rows.length" ref="output" :class="{wrap}" tabindex="0" aria-label="日志内容" @scroll="onScroll"><span
          v-if="tail===5000 && lines.length===5000" class="log-limit">Rock 仅展示最近 5000 行日志。如需更早的日志，请联系运维人员。</span><span
          v-for="row in rows" :key="row.number" class="log-row" :class="[row.level, {found:selected === row.number}]" :data-line="row.number"
          ><time v-if="timestamps && row.local" :title="row.stamp" :datetime="row.stamp">{{ row.local }}</time><span class="log-text"><template
            v-for="(part,i) in row.parts" :key="i"><mark v-if="i%2">{{ part }}</mark><template v-else>{{ part }}</template></template></span></span></pre>
        <p v-else-if="lines.length" class="log-message">没有匹配的日志。<button @click="keyword = level = ''">清除筛选</button></p>
        <p v-else class="log-message">{{ previous ? '上一次实例' : '当前容器' }}{{ since ? `最近 ${ranges.get(since)} ` : '' }}没有日志输出。</p>
        <footer>
          <span class="log-mode" :class="{live:running && result}">{{ error ? '读取失败' : previous ? '上一次实例' : !result ? '连接中' : running ? '实时跟随' : '阅读中' }}</span>
          <button v-if="pending && !previous" class="log-resume" @click="resume"><ArrowDown :size="14" />{{ keyword || level ? '有新日志，清除筛选并直达最新' : '有新日志，直达最新' }}</button>
          <span>{{ rows.length }}<template v-if="rows.length !== lines.length"> / {{ lines.length }}</template> 行</span>
          <span v-if="result?.truncated && lines.length < tail" class="log-truncated">日志可能已截断</span>
          <span role="status">{{ notice }}</span><span v-if="updated">更新于 {{ updated }}</span>
          <button aria-label="跳到首行" title="跳到首行" :disabled="!rows.length" @click="jump(false)"><ArrowUpToLine :size="15" /></button>
          <button aria-label="跳到末行" title="跳到末行" :disabled="!rows.length" @click="jump(true)"><ArrowDownToLine :size="15" /></button>
        </footer>
      </section>
    </div>
  </Teleport>
</template>
