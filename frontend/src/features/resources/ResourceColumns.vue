<script setup lang="ts">
defineProps<{columns:[string,string][]}>()
</script>

<template>
  <thead><tr>
    <th v-for="[field, label] in columns" :key="field" scope="col">{{ field }}<span class="resource-gloss">（{{ label }}）</span></th>
  </tr></thead>
</template>
