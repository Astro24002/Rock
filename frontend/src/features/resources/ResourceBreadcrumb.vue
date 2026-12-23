<script setup lang="ts">
import { computed } from 'vue'
import { ChevronRight } from '@lucide/vue'
import { useSession } from '../../app/session'
import { kinds, menuLabel, type ResourceKind } from './catalog'
import { scopeQuery, type Controller, type ResourceRef } from './resourceTrail'
import ResourceSwitch from './ResourceSwitch.vue'

const props = defineProps<{
  namespace: string
  kind?: ResourceKind
  creating?: boolean
  item?: ResourceRef
  ancestors: Controller[]
  logs?: boolean
}>()
const session = useSession()
interface Crumb { label:string; kind:string; owner?:Controller; resource?:ResourceRef }
const crumbs = computed(() => {
  const {kind, item, ancestors} = props
  const path: Crumb[] = [{label:'资源管理', kind:'overview'}]
  if (!kind) return path
  let owner: Controller | undefined
  for (const resource of ancestors) {
    const parent = kinds.find(k => k.path === resource.kind)
    if (!parent) continue
    path.push({label:menuLabel(parent), kind:parent.path, owner}, {label:parent.label, kind:parent.path, resource, owner})
    owner = resource
  }
  path.push({label:kinds.includes(kind) ? menuLabel(kind) : kind.label, kind:kind.path, owner})
  if (item) path.push({label:kind.label, kind:kind.path, resource:item, owner})
  if (props.creating) path.push({label:'新增资源', kind:''})
  return path
})
</script>

<template>
  <Teleport defer to=".breadcrumb">
    <template v-for="(crumb, i) in crumbs" :key="i">
      <ChevronRight v-if="i" aria-hidden="true" />
      <span v-if="crumb.resource?.owner_uid && !crumb.owner" id="page-title" aria-current="page" :title="crumb.resource.name">{{ crumb.resource.name }}</span>
      <ResourceSwitch v-else-if="crumb.resource" :key="`${crumb.resource.uid}/${crumb.owner?.uid}`" :item="crumb.resource"
        :kind="crumb.kind" :label="crumb.label" :namespace="namespace" :owner="crumb.owner" :logs="logs"
        :current="i === crumbs.length - 1" :child-list="!item && i === crumbs.length - 2 ? kind?.path : undefined" />
      <span v-else-if="i === crumbs.length - 1" id="page-title" aria-current="page" :title="crumb.label">{{ crumb.label }}</span>
      <RouterLink v-else custom v-slot="{href, navigate}" :to="{path:'/runtime/resources', query:{team:session.team?.team_id, namespace, kind:crumb.kind, ...scopeQuery(crumb.owner)}}">
        <a :href="href" @click="navigate">{{ crumb.label }}</a>
      </RouterLink>
    </template>
  </Teleport>
</template>
