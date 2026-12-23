<script setup lang="ts">
import { computed, ref } from 'vue'
import { Eye, EyeOff, Plus, Trash2 } from '@lucide/vue'
import type { Fields } from './manifest'

const props = defineProps<{root:Fields; field:string; label:string; multiline?:boolean; secret?:boolean}>()
const rows = computed(() => Object.entries(props.root[props.field] || {}))
const reveal = ref(false)
function add() {
  const keys = new Set(rows.value.map(([key]) => key))
  let index = keys.size + 1
  while (keys.has(`key-${index}`)) index++
  props.root[props.field] = {...props.root[props.field], [`key-${index}`]:''}
}
function rename(index:number, event:Event) {
  const input = event.target as HTMLInputElement
  const before = rows.value[index][0]
  if (input.value !== before && Object.hasOwn(props.root[props.field],input.value)) {
    input.value = before
    input.setCustomValidity('键名不能重复')
    input.reportValidity()
    input.setCustomValidity('')
    return
  }
  props.root[props.field] = Object.fromEntries(rows.value.map((pair,i) => i === index ? [input.value,pair[1]] : pair))
}
</script>

<template>
  <div class="mf-map">
    <div class="mf-title"><h3>{{ label }}</h3>
      <button v-if="secret && rows.length" :title="reveal ? '隐藏值' : '显示值'" @click="reveal = !reveal"><component :is="reveal ? EyeOff : Eye" :size="15" /></button>
      <button @click="add"><Plus :size="14" />添加{{ label }}</button>
    </div>
    <div v-for="([key,val],i) in rows" :key="i" class="mf-row">
      <input required :aria-label="`${label}键 ${i+1}`" placeholder="Key" :value="key" @input="rename(i,$event)">
      <textarea v-if="multiline || (secret && reveal)" v-model="root[field][key]" :aria-label="`${label}值 ${i+1}`" placeholder="Value" rows="2"></textarea>
      <input v-else :type="secret ? 'password' : 'text'" :aria-label="`${label}值 ${i+1}`" :value="val" autocomplete="new-password" placeholder="Value"
        @input="root[field][key] = ($event.target as HTMLInputElement).value">
      <button :title="`移除${label} ${i+1}`" @click="delete root[field][key]"><Trash2 :size="15" /></button>
    </div>
  </div>
</template>
