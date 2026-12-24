<script setup lang="ts">
import { computed, nextTick, ref, useId } from 'vue'
import { ChevronDown } from '@lucide/vue'

const props = defineProps<{label:string; hint:string; options:string[]; modelValue?:string|number; required?:boolean}>()
const emit = defineEmits<{'update:modelValue':[value:string]}>()
const id = useId()
const input = ref<HTMLInputElement>()
const open = ref(false), above = ref(false), active = ref(-1), query = ref('')
const matches = computed(() => props.options.filter(value => value.includes(query.value)))

function show(filter = '') {
  const box = input.value!.getBoundingClientRect()
  const frame = input.value!.closest('fieldset')!.getBoundingClientRect()
  above.value = frame.bottom - box.bottom < 156 && box.top - frame.top > frame.bottom - box.bottom
  active.value = -1
  query.value = filter
  open.value = true
}
function change(event:Event) {
  const value = (event.target as HTMLInputElement).value
  emit('update:modelValue',value)
  show(value)
}
function choose(value:string) {
  emit('update:modelValue',value)
  open.value = false
}
function move(step:number) {
  if (!open.value) show()
  const count = matches.value.length
  if (!count) return
  active.value = active.value < 0 ? (step > 0 ? 0 : count-1) : (active.value+step+count)%count
  nextTick(() => document.getElementById(`${id}-${active.value}`)?.scrollIntoView({block:'nearest'}))
}
</script>

<template>
  <div class="mf-choice">
    <label>{{ label }}
      <input ref="input" role="combobox" autocomplete="off" :spellcheck="false" :required="required" :placeholder="hint"
        aria-autocomplete="list" :aria-expanded="open" :aria-controls="open ? id : undefined"
        :aria-activedescendant="open && matches[active] ? `${id}-${active}` : undefined" :value="modelValue ?? ''"
        @input="change" @focus="show()" @click="show()" @blur="open = false" @keydown.esc.stop="open = false"
        @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)" @keydown.enter.prevent="open && matches[active] ? choose(matches[active]) : open = false">
      <ChevronDown :size="15" aria-hidden="true" />
    </label>
    <div v-if="open" :id="id" role="listbox" :aria-label="label" :class="{above}" @mousedown.prevent>
      <button v-for="(value,i) in matches" :id="`${id}-${i}`" :key="value" role="option" type="button" tabindex="-1"
        :class="{active:i===active}" :aria-selected="String(modelValue) === value" @click="choose(value)">{{ value }}</button>
      <span v-if="!matches.length">无匹配项，可直接输入</span>
    </div>
  </div>
</template>
