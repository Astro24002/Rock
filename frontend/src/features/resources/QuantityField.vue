<script setup lang="ts">
import { computed, ref } from 'vue'

const props=defineProps<{field:string;label:string;value:string;disabled:boolean}>()
const emit=defineEmits<{change:[value:string]}>()
const cpu=props.field.endsWith('.cpu')
const units=cpu ? ['m',''] : ['Mi','Gi','Ti']
// Keep the decimal text intact, including byte counts larger than Number.MAX_SAFE_INTEGER.
const amount=computed(()=>props.value.match(/^[\d.]+/)?.[0] || '')
const unit=ref(props.value ? props.value.slice(amount.value.length) : units[0])
if (!units.includes(unit.value)) units.push(unit.value)
function unitName(suffix:string) {
  if (cpu && suffix==='m') return 'm（毫核）'
  return suffix || (cpu ? 'Core（核）' : 'B（字节）')
}
function input(event:Event) {
  const target=event.target as HTMLInputElement
  if (target.value && !/^(?:\d+\.?\d*|\.\d+)$/.test(target.value)) {
    target.value=amount.value
    return
  }
  emit('change',target.value ? target.value+unit.value : '')
}
function select(event:Event) {
  unit.value=(event.target as HTMLSelectElement).value
  if (amount.value) emit('change',amount.value+unit.value)
}
</script>

<template>
  <div class="edit-field quantity-field">
    <input type="text" inputmode="decimal" autocomplete="off" :spellcheck="false" :data-field="field" :aria-label="label"
      :disabled="disabled" :value="amount" placeholder="未设置" @input="input" />
    <select :aria-label="label+'单位'" :data-unit="field" :disabled="disabled" :value="unit" @change="select">
      <option v-for="suffix in units" :key="suffix" :value="suffix">{{ unitName(suffix) }}</option>
    </select>
  </div>
</template>
