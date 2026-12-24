<script setup lang="ts">
import { computed, useId } from 'vue'
import { Minus, Plus } from '@lucide/vue'
import { fields, maxReplicas, useResourceEdit } from './resourceEdit'
import QuantityField from './QuantityField.vue'

const props=defineProps<{section:string;field:string;label?:boolean}>()
const edit=useResourceEdit()
const id=useId()
const draft=computed(()=>edit.draft[props.section])
const original=computed(()=>edit.live?.sections?.find(s=>s.key===props.section)?.values[props.field])
const count=computed(()=>Number(draft.value?.replicas))
const stepDisabled=computed(()=>edit.busy || edit.stale || !Number.isInteger(count.value) || count.value<0 || count.value>maxReplicas)
const placeholder=computed(()=>{
  if (props.field==='IMAGE_TAG') return draft.value.IMAGE_DIGEST ? '可选' : 'latest（默认）'
  if (props.field==='IMAGE_DIGEST') return 'sha256:…'
  return ''
})
const options=computed(()=>{
  if (props.field==='service') return edit.services.map(s=>s.name)
  if (props.field!=='servicePort') return []
  return (edit.services.find(s=>s.name===draft.value?.service)?.ports || []).filter(p=>p.protocol==='TCP')
    .flatMap(p=>p.name?[String(p.port),p.name]:[String(p.port)])
})
function setValue(value:string) {
  if (props.field==='IMAGE_DIGEST') value=value.trim().replace(/^@/,'')
  if (props.field==='IMAGE_DIGEST' || props.field==='IMAGE_TAG') delete edit.keptTags[props.section]
  if (props.field==='service' && draft.value.service!==value) draft.value.servicePort=''
  draft.value[props.field]=value
  edit.error=''
}
function update(event:Event) {
  setValue((event.target as HTMLInputElement).value)
}
</script>

<template>
  <QuantityField v-if="draft && original!==undefined && section.startsWith('resources:')" :key="section+':'+field"
    :field="field" :label="fields[field]" :value="draft[field]" :class="{modified:draft[field]!==original}"
    :disabled="edit.busy || edit.stale" @change="setValue" />
  <div v-else-if="draft && original!==undefined && field==='replicas'" class="edit-field replica-stepper" :class="{modified:draft[field]!==original}">
    <button type="button" aria-label="减少一个副本" title="减少一个副本" :disabled="stepDisabled || count===0" @click="setValue(String(count-1))"><Minus :size="18" /></button>
    <input type="number" min="0" :max="maxReplicas" step="1" :aria-label="fields[field]" :data-field="field" :value="draft[field]" :disabled="edit.busy || edit.stale" @input="update" />
    <button type="button" aria-label="增加一个副本" title="增加一个副本" :disabled="stepDisabled || count===maxReplicas" @click="setValue(String(count+1))"><Plus :size="18" /></button>
  </div>
  <label v-else-if="draft && original!==undefined" class="edit-field" :class="{modified:draft[field]!==original}">
    <span v-if="label">{{ field }}<span class="resource-gloss">（{{ fields[field] }}）</span></span>
    <select v-if="field==='pathType'" :aria-label="fields[field]" :value="draft[field]" :disabled="edit.busy || edit.stale" @change="update">
      <option>Prefix</option><option>Exact</option><option>ImplementationSpecific</option>
    </select>
    <input v-else :aria-label="fields[field]" :data-field="field" :value="draft[field]" autocomplete="off" :spellcheck="false" :disabled="edit.busy || edit.stale"
      :type="field==='port'?'number':'text'" :min="field==='port'?1:undefined" :max="field==='port'?65535:undefined"
      :list="options.length?id:undefined" :placeholder="placeholder" @input="update" />
    <datalist v-if="options.length" :id="id"><option v-for="option in options" :key="option" :value="option" /></datalist>
  </label>
  <slot v-else />
</template>
