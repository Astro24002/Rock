<script setup lang="ts">
import { computed, nextTick, ref, shallowRef } from 'vue'
import { useRouter } from 'vue-router'
import { ChevronDown, Search } from '@lucide/vue'
import { message } from '../../api/client'
import { useSession } from '../../app/session'
import { children, scopeQuery, topologyPath, type Controller, type ResourceRef } from './resourceTrail'
import type { Topology } from './ResourceTopology.vue'
import { useWorkspace } from './workspace'

const props = defineProps<{
  item: ResourceRef; kind:string; label:string; namespace:string; current:boolean
  owner?:Controller; childList?:string; logs?:boolean
}>()
const session = useSession()
const router = useRouter()
const {navigate} = useWorkspace()
const trigger = ref<HTMLButtonElement>()
const menu = ref<HTMLElement>()
const open = ref(false)
const query = ref('')
const error = ref('')
const options = shallowRef<ResourceRef[]>()
const matches = computed(() => options.value?.filter(n => n.name.includes(query.value.trim().toLowerCase())) || [])
let revision = 0

async function show() {
  const request = ++revision
  const signal = session.signal
  const {namespace, kind, owner} = props
  open.value = true
  options.value = undefined
  query.value = error.value = ''
  nextTick(() => menu.value?.querySelector('input')?.focus())
  try {
    const items = owner ? children(await session.api<Topology>(topologyPath(namespace, owner)), owner, kind)
      : (await session.api<{items:ResourceRef[]}>(`/resources/namespaces/${encodeURIComponent(namespace)}/${kind}`)).items
    if (request === revision && !signal.aborted) options.value = items
  } catch (cause) {
    if (request === revision && !signal.aborted) error.value = message(cause)
  }
}
function close() {
  open.value = false
  trigger.value?.focus()
}
function leave(event:FocusEvent) {
  if (!(event.currentTarget as HTMLElement).contains(event.relatedTarget as Node)) open.value = false
}
function move(event:KeyboardEvent) {
  const buttons = Array.from(menu.value!.querySelectorAll('button'))
  const index = buttons.indexOf(event.target as HTMLButtonElement)
  if (!buttons.length) return
  const down = event.key === 'ArrowDown'
  if (index < 0) buttons[down ? 0 : buttons.length-1].focus()
  else buttons[(index + (down ? 1 : -1) + buttons.length) % buttons.length].focus()
}
function select(option:ResourceRef) {
  close()
  if (option.uid === props.item.uid) return
  const {namespace, kind, childList} = props
  if (childList) {
    router.push({query:{team:session.team?.team_id, namespace, kind:childList, ...scopeQuery({...option, kind})}})
  } else navigate(kind, namespace, option.uid, kind === 'pods' && props.logs)
}
</script>

<template>
  <div class="resource-switch" @focusout="leave" @keydown.esc="close">
    <RouterLink v-if="!current" custom v-slot="{href, navigate:follow}" :to="{query:{team:session.team?.team_id, namespace, kind, resource_uid:item.uid}}">
      <a :href="href" :title="item.name" @click="follow">{{ item.name }}</a>
    </RouterLink>
    <button ref="trigger" class="resource-switch-trigger" :aria-current="current ? 'page' : undefined" :aria-expanded="open"
      :aria-label="`切换 ${label}：${item.name}`" :title="`切换 ${label}：${item.name}`" @click="open ? close() : show()" @keydown.down.prevent="show">
      <span v-if="current">{{ item.name }}</span><ChevronDown aria-hidden="true" />
    </button>
    <div v-if="open" ref="menu" class="resource-switch-menu" @keydown.down.prevent="move" @keydown.up.prevent="move">
      <label><Search aria-hidden="true" /><input v-model="query" type="search" :placeholder="`搜索 ${label}`" :aria-label="`搜索 ${label}`"
        @keydown.enter.prevent="matches[0] && select(matches[0])" /></label>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-else-if="!options" role="status">正在加载…</p>
      <p v-else-if="!matches.length" role="status">暂无匹配的 {{ label }}</p>
      <div v-else class="resource-switch-options">
        <button v-for="option in matches" :key="option.uid" :aria-pressed="option.uid === item.uid" @click="select(option)">{{ option.name }}</button>
      </div>
    </div>
  </div>
</template>
