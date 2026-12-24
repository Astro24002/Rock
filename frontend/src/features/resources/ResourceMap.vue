<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Graph, layout, type Point } from '@dagrejs/dagre'
import { Minus, Plus, Search } from '@lucide/vue'
import { statusTone, types, type PanoramaNode } from './panorama'

const props = defineProps<{items:PanoramaNode[]}>()
const emit = defineEmits<{locate:[kind:string, uid:string]}>()
const query = ref('')
const showIdle = ref(false)
const manual = ref<number>()
const available = ref(0)
const page = ref(0)
const viewport = ref<HTMLElement>()
const width = 190, height = 76, pageSize = 80
const relations = {owner:'控制', network:'路由 / 选择', volume:'挂载声明'}
type Edge = {from:string; to:string; type:keyof typeof relations}
const active = computed(() => props.items.filter(n => n.status !== 'Idle'))
const idleCount = computed(() => props.items.length - active.value.length)
const visible = computed(() => showIdle.value ? props.items : active.value)
const index = computed(() => new Map(visible.value.map(n => [n.uid,n])))
const edges = computed(() => {
  const links:Edge[] = []
  for (const n of visible.value) {
    if (n.owner_uid && index.value.has(n.owner_uid)) links.push({from:n.owner_uid,to:n.uid,type:'owner'})
    for (const to of n.targets || []) {
      if (index.value.has(to)) links.push({from:n.uid,to,type:n.kind === 'pods' ? 'volume' : 'network'})
    }
  }
  return links
})
const matches = computed(() => {
  const q = query.value.trim().toLowerCase()
  return new Set(visible.value.filter(n => !q || `${types.get(n.kind)?.label} ${n.name}`.toLowerCase().includes(q)).map(n => n.uid))
})
const isolated = computed(() => {
  const linked = new Set(edges.value.flatMap(e => [e.from,e.to]))
  return visible.value.filter(n => !linked.has(n.uid) && matches.value.has(n.uid))
})
const links = computed(() => edges.value.filter(e => matches.value.has(e.from) || matches.value.has(e.to)))
const diagram = computed(() => {
  const g = new Graph().setGraph({rankdir:'LR', ranksep:48, nodesep:18, marginx:18, marginy:18})
  const part = links.value.slice(page.value*pageSize, (page.value+1)*pageSize)
  for (const {from,to} of part) {
    g.setNode(from,{width,height}).setNode(to,{width,height}).setEdge(from,to,{})
  }
  if (part.length) layout(g)
  return {
    width:g.graph().width, height:g.graph().height,
    nodes:g.nodes().map(id => ({node:index.value.get(id)!, x:g.node(id).x-width/2, y:g.node(id).y-height/2})),
    paths:part.map(e => ({...e,points:g.edge(e.from,e.to).points.map((p:Point) => `${p.x},${p.y}`).join(' ')})),
  }
})
const zoom = computed(() => manual.value ?? (available.value && diagram.value.width
  ? Math.max(75,Math.min(100,Math.floor(available.value*100/diagram.value.width))) : 100))
watch(viewport, (el,_,cleanup) => {
  if (!el) return
  const observer = new ResizeObserver(() => { available.value = el.clientWidth })
  observer.observe(el)
  cleanup(() => observer.disconnect())
})
watch([query,showIdle], () => { page.value = 0 })
watch([query,showIdle,page], () => viewport.value?.scrollTo(0,0))

function open(n: PanoramaNode) {
  if (n.kind === 'replicasets') query.value = n.name
  else emit('locate',n.kind,n.uid)
}
</script>

<template>
  <section aria-label="资源全景图" class="resource-map">
    <header class="resource-filters">
      <h2>资源全景图 <span class="count-badge">{{ visible.length }} 个资源</span></h2>
      <label v-if="idleCount" class="map-idle"><input v-model="showIdle" type="checkbox">显示 Idle（{{ idleCount }}）</label>
      <label><Search :size="15" /><input v-model="query" type="search" aria-label="搜索全景图" placeholder="搜索资源名称或类型"></label>
    </header>
    <p v-if="!matches.size" class="resource-state" role="status">{{ !items.length ? '当前没有可见资源。' : !visible.length ? '当前资源均为 Idle，已隐藏。' : '没有匹配的资源。' }}</p>
    <template v-if="links.length">
      <div class="map-tools">
        <span v-for="(label,key) in relations" :key="key"><i :class="key" />{{ label }}</span>
        <strong>{{ links.length }} 条关系</strong>
        <template v-if="links.length > pageSize">
          <button :disabled="!page" @click="page--">上一页</button>{{ page+1 }}/{{ Math.ceil(links.length/pageSize) }}
          <button :disabled="(page+1)*pageSize >= links.length" @click="page++">下一页</button>
        </template>
        <button :disabled="zoom<=40" title="缩小" aria-label="缩小" @click="manual=Math.max(40,zoom-10)"><Minus :size="15" /></button>
        <button title="适应宽度" aria-label="重置缩放" @click="manual=undefined">{{ zoom }}%</button>
        <button :disabled="zoom>=160" title="放大" aria-label="放大" @click="manual=Math.min(160,zoom+10)"><Plus :size="15" /></button>
      </div>
      <div ref="viewport" class="map-viewport" tabindex="0" aria-label="资源关系">
        <svg :width="diagram.width*zoom/100" :height="diagram.height*zoom/100" :viewBox="`0 0 ${diagram.width} ${diagram.height}`">
          <defs>
            <marker v-for="(_,key) in relations" :id="`arrow-${key}`" :key="key" viewBox="0 0 8 8" refX="8" refY="4" markerWidth="5" markerHeight="5" orient="auto">
              <path :class="key" d="M0 0 L8 4 L0 8 Z" />
            </marker>
          </defs>
          <polyline v-for="e in diagram.paths" :key="e.from+e.to" :class="e.type" :points="e.points" :marker-end="`url(#arrow-${e.type})`">
            <title>{{ relations[e.type] }}</title>
          </polyline>
          <foreignObject v-for="{node,x,y} in diagram.nodes" :key="node.uid" :x="x" :y="y" :width="width" :height="height">
            <button class="map-node" :class="{matched:query.trim() && matches.has(node.uid)}" :data-kind-node="node.kind"
              :title="node.kind==='replicasets' ? `聚焦 ${node.name}` : node.name" @click="open(node)">
              <span><component :is="types.get(node.kind)?.icon" :size="14" />{{ types.get(node.kind)?.label }}
                <small :class="statusTone(node.status)">{{ node.status }}</small></span>
              <b>{{ node.name }}</b>
            </button>
          </foreignObject>
        </svg>
      </div>
    </template>
    <template v-if="isolated.length">
      <h3>未关联资源 <span class="count-badge">{{ isolated.length }}</span></h3>
      <div class="map-isolated">
        <button v-for="n in isolated" :key="n.uid" class="map-node" :title="n.name" :disabled="n.kind==='replicasets'" @click="open(n)">
          <span><component :is="types.get(n.kind)?.icon" :size="14" />{{ types.get(n.kind)?.label }}<small :class="statusTone(n.status)">{{ n.status }}</small></span>
          <b>{{ n.name }}</b>
        </button>
      </div>
    </template>
  </section>
</template>
