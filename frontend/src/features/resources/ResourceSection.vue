<script setup lang="ts">
import { ref, useId, type Component } from 'vue'
import { ChevronDown } from '@lucide/vue'

defineProps<{icon?:Component; name:string; label:string; count?:number; context?:string; sub?:boolean}>()
const expanded = ref(true)
const contentId = useId()
</script>

<template>
  <section class="resource-section" :class="{'resource-subsection':sub}">
    <div class="resource-section-title">
      <component :is="sub ? 'h3' : 'h2'">
        <button type="button" class="resource-section-toggle" :aria-expanded="expanded" :aria-controls="contentId"
          :title="(expanded ? '收起' : '展开') + label" @click="expanded = !expanded">
          <component v-if="icon" :is="icon" :size="18" aria-hidden="true" />
          <span>{{ name }}<span class="resource-gloss">（{{ label }}）</span></span>
          <small v-if="count != null">{{ count }}</small>
          <strong v-if="context">{{ context }}</strong>
          <ChevronDown class="section-chevron" :size="16" aria-hidden="true" />
        </button>
      </component>
      <slot v-if="expanded" name="actions" />
    </div>
    <div :id="contentId" v-show="expanded" class="resource-section-content"><slot /></div>
  </section>
</template>
