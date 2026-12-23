<script setup lang="ts">
import { computed } from 'vue'
import type { Fields } from './manifest'

// Paths are supplied only by the form templates, never by an uploaded manifest.
const props = defineProps<{
  root: Fields; path:string; label:string; options?:string[]; hint?:string
  type?:'number'|'port'|'lines'; min?:number; max?:number; required?:boolean
}>()
const keys = computed(() => props.path.split('.'))
const value = computed(() => keys.value.reduce((node,key) => node?.[key], props.root as any))
function update(event:Event) {
  const raw = (event.target as HTMLInputElement).value
  const path = [...keys.value], last = path.pop()!
  let node = props.root
  for (const key of path) node = node[key] ??= {}
  if (raw === '' && !props.required) delete node[last]
  else if (props.type === 'lines') node[last] = raw.split('\n')
  else if (raw && (props.type === 'number' || (props.type === 'port' && /^\d+$/.test(raw)))) node[last] = Number(raw)
  else node[last] = raw
}
</script>

<template>
  <label><span>{{ label }}</span>
    <select v-if="options" :value="value ?? ''" :required="required" @change="update">
      <option v-if="!required || !value" value="">{{ hint || '默认' }}</option>
      <option v-for="item in options" :key="item">{{ item }}</option>
    </select>
    <textarea v-else-if="type === 'lines'" rows="2" :value="value?.join('\n')" :placeholder="hint" @input="update"></textarea>
    <input v-else :type="type === 'number' ? 'number' : 'text'" :value="value" :min="min" :max="max" :required="required" :placeholder="hint" @input="update">
  </label>
</template>
