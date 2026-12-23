<script setup lang="ts">
defineProps<{field:string; label:string; wide?:boolean; full?:boolean}>()
</script>

<template>
  <div :class="{'fact-wide':wide, 'fact-full':full}">
    <dt><span lang="en">{{ field }}</span><span class="resource-gloss">（<span>{{ label }}</span>）</span></dt>
    <dd><slot /></dd>
  </div>
</template>
