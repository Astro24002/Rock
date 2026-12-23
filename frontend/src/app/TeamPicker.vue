<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { Check, ChevronDown } from '@lucide/vue'
import { roleText, useSession } from './session'

const session = useSession()
const emit = defineEmits<{pick: [id: string]}>()
const open = ref(false)
const trigger = ref<HTMLButtonElement>()
const list = ref<HTMLElement>()
const name = computed(() => session.team?.name || (session.teams.length ? '选择团队' : '暂无可用团队'))
const label = computed(() => session.team ? roleText(session.team) : '尚未选择')

function show() {
  open.value = true
  nextTick(() => (list.value?.querySelector<HTMLButtonElement>('[aria-selected=true]') || list.value?.querySelector('button'))?.focus())
}
function close() {
  open.value = false
  trigger.value?.focus()
}
function move(event: KeyboardEvent) {
  const items = Array.from(list.value!.querySelectorAll('button'))
  const i = items.indexOf(event.target as HTMLButtonElement)
  const index = ({Home:0, End:items.length-1, ArrowUp:i-1, ArrowDown:i+1} as Record<string, number>)[event.key]
  if (index === undefined) return
  event.preventDefault()
  items[(index + items.length) % items.length].focus()
}
function leave(event: FocusEvent) {
  if (!(event.currentTarget as HTMLElement).contains(event.relatedTarget as Node)) open.value = false
}
</script>

<template>
  <div class="team-switcher" @focusout="leave" @keydown.esc="close">
    <span id="team-selector-label" class="visually-hidden">当前团队</span>
    <button ref="trigger" id="team-switch-trigger" class="team-switcher-visual" aria-haspopup="listbox" :aria-expanded="open"
      aria-controls="team-switch-list" aria-labelledby="team-selector-label team-switch-name team-switch-role" :title="name + ' / ' + label"
      :disabled="!session.teams.length" @click="open ? close() : show()" @keydown.down.prevent="show" @keydown.up.prevent="show">
      <strong id="team-switch-name">{{ name }}</strong><span id="team-switch-role">{{ label }}</span>
      <span data-icon="ChevronDown"><ChevronDown /></span>
    </button>
    <select id="team-select" tabindex="-1" aria-hidden="true" :value="session.team?.team_id || ''" :title="name + ' / ' + label"
      :disabled="!session.teams.length" @change="emit('pick', ($event.target as HTMLSelectElement).value)">
      <option value="" disabled>选择一个有效团队</option>
      <option v-for="t in session.teams" :key="t.team_id" :value="t.team_id">{{ t.name }} / {{ roleText(t) }}</option>
    </select>
    <div ref="list" id="team-switch-list" class="team-switch-list" role="listbox" aria-label="切换团队" :hidden="!open" @keydown="move">
      <button v-for="t in session.teams" :key="t.team_id" :data-team-option="t.team_id" class="team-switch-option" tabindex="-1"
        role="option" :aria-selected="session.team?.team_id === t.team_id" :title="t.name" @click="close(); emit('pick', t.team_id)">
        <span class="team-option-copy"><strong>{{ t.name }}</strong><span v-if="t.is_default" class="team-default-tag">默认</span><small>{{ roleText(t) }}</small></span>
        <Check v-if="session.team?.team_id === t.team_id" class="team-option-check" />
      </button>
    </div>
  </div>
</template>
