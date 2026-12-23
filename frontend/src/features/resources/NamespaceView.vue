<script setup lang="ts">
import { computed } from 'vue'
import { ChevronRight, Workflow } from '@lucide/vue'
import type { ResourceGroup } from './catalog'
import { statusTone, types, type PanoramaNode } from './panorama'
import ResourceMap from './ResourceMap.vue'

const props = defineProps<{items: PanoramaNode[]; groups: ResourceGroup[]; unavailable: string[]; mapView: boolean}>()
defineEmits<{locate:[kind:string, uid?:string]}>()
const pods = computed(() => props.items.filter(n => n.kind === 'pods'))
const counts = computed(() => {
  const values = new Map<string, number>()
  for (const n of props.items) values.set(n.kind, (values.get(n.kind) || 0) + 1)
  return values
})
const statuses = computed(() => {
  const groups = [
    {label:'运行中', tone:'success', count:0}, {label:'已完成', tone:'complete', count:0},
    {label:'等待中', tone:'warning', count:0}, {label:'异常', tone:'error', count:0},
  ]
  for (const {status} of pods.value) {
    const i = status === 'Running' ? 0 : status === 'Succeeded' ? 1 : ['Pending','Terminating'].includes(status) ? 2 : 3
    groups[i].count++
  }
  let offset = 0
  return groups.map(g => {
    const x = offset
    offset += g.count
    return {...g, x}
  })
})
const attention = computed(() => props.items.filter(n => n.kind !== 'replicasets' &&
  ['NotReady','Failed','Pending','Unknown','Lost'].includes(n.status))
  .sort((a,b) => Number(statusTone(b.status)==='error') - Number(statusTone(a.status)==='error')))
const restarted = computed(() => pods.value.filter(n => n.restarts).sort((a,b) => b.restarts! - a.restarts!))
</script>

<template>
  <p v-if="unavailable.length" role="status" class="namespace-notice">以下资源不可读，未计入当前视图：{{ unavailable.map(k => types.get(k)?.label).join('、') }}</p>
  <ResourceMap v-if="mapView" :items="items" @locate="(k,uid) => $emit('locate',k,uid)" />
  <section v-else class="namespace-overview" aria-label="命名空间概览">
    <header class="resource-filters">
      <h2>概览</h2>
      <button class="button resource-add" @click="$emit('locate','panorama')"><Workflow :size="16" />资源全景图</button>
    </header>
    <div v-if="!unavailable.includes('pods')" class="pod-summary">
      <button @click="$emit('locate','pods')"><strong>{{ pods.length }}</strong> Pods <ChevronRight :size="16" /></button>
      <div>
        <svg xmlns="http://www.w3.org/2000/svg" :viewBox="`0 0 ${pods.length || 1} 1`" preserveAspectRatio="none" aria-hidden="true">
          <rect v-for="s in statuses" :key="s.label" :class="s.tone" :x="s.x" :width="s.count" height="1" />
        </svg>
        <div class="pod-legend"><span v-for="s in statuses" :key="s.label"><i :class="s.tone" />{{ s.label }} <b>{{ s.count }}</b></span></div>
      </div>
    </div>
    <div class="namespace-columns">
      <div>
        <template v-for="group in groups" :key="group.name">
          <template v-if="group.kinds[0].path !== 'events'">
            <h3>{{ group.name }}</h3>
            <button v-for="k in group.kinds" :key="k.path" @click="$emit('locate', k.path)">
              <component :is="k.icon" :size="16" />{{ k.label }}<b>{{ unavailable.includes(k.path) ? '不可读' : counts.get(k.path) || 0 }}</b><ChevronRight :size="15" />
            </button>
          </template>
        </template>
      </div>
      <div>
        <h3>需要关注 <span class="count-badge">{{ attention.length }}</span></h3>
        <div class="namespace-signals">
          <button v-for="n in attention" :key="n.uid" @click="$emit('locate',n.kind,n.uid)">
            <span><small>{{ types.get(n.kind)?.label }}</small>{{ n.name }}</span><span class="badge" :class="statusTone(n.status)">{{ n.status }}</span>
          </button>
          <p v-if="!attention.length">可见资源中暂无异常或等待中的对象。</p>
        </div>
        <template v-if="!unavailable.includes('pods')">
          <h3>Pod 重启次数</h3>
          <div class="namespace-signals">
            <button v-for="n in restarted" :key="n.uid" @click="$emit('locate',n.kind,n.uid)">{{ n.name }}<b>{{ n.restarts }}</b><ChevronRight :size="15" /></button>
            <p v-if="!restarted.length">暂无重启记录。</p>
          </div>
        </template>
      </div>
    </div>
  </section>
</template>
