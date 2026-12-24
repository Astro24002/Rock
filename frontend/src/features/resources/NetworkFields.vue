<script setup lang="ts">
import { useResourceEdit } from './resourceEdit'
import EditField from './EditField.vue'
import ResourceFact from './ResourceFact.vue'

defineProps<{service:boolean}>()
const edit=useResourceEdit()
</script>

<template>
  <template v-if="edit.live">
    <ResourceFact v-for="s in edit.live.sections" :key="s.key" :field="service?'ports':'rules'" :label="service?'端口':'路由'" full>
      <strong>{{ s.target }}</strong>
      <div class="network-fields">
        <EditField v-for="key in service?['port','targetPort']:['path','pathType','service','servicePort']" :key="key" :section="s.key" :field="key" label />
      </div>
    </ResourceFact>
  </template>
  <slot v-else />
</template>
