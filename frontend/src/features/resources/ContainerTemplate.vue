<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Check, ChevronDown, Copy, LockKeyhole, X } from '@lucide/vue'
import { copyText } from '../../app/clipboard'
import { needsDigestChoice, useResourceEdit } from './resourceEdit'
import { splitImage, type Container } from './workload'
import EditField from './EditField.vue'

const props=defineProps<{container:Container;selected:boolean}>()
defineEmits<{select:[]}>()
const edit=useResourceEdit()
const section=computed(()=>'image:'+props.container.name)
const draft=computed(()=>edit.draft[section.value])
const image=computed(()=>splitImage(props.container.image))
const digest=computed(()=>draft.value?.IMAGE_DIGEST ?? image.value.IMAGE_DIGEST)
const modified=computed(()=>draft.value && digest.value!==edit.live?.sections?.find(s=>s.key===section.value)?.values.IMAGE_DIGEST)
const disabled=computed(()=>edit.busy || edit.stale)
const expanded=ref(false)
const copyState=ref('')
let timer:ReturnType<typeof setTimeout>
watch(draft,()=>{expanded.value=false})
watch(digest,()=>{copyState.value=''})
onBeforeUnmount(()=>clearTimeout(timer))
async function copy() {
  try { await copyText(digest.value); copyState.value='已复制' }
  catch { expanded.value=true; copyState.value='复制失败，请手动选择摘要' }
  clearTimeout(timer)
  timer=setTimeout(()=>{copyState.value=''},2000)
}
function resolvePin(keep:boolean) {
  if (keep) edit.keptTags[section.value]=draft.value.IMAGE_TAG
  else {
    delete edit.keptTags[section.value]
    draft.value.IMAGE_DIGEST=''
  }
  edit.error=''
}
</script>

<template>
  <tbody>
    <tr class="workload-row" :class="{'container-selected':selected}">
      <td><button :aria-pressed="selected" @click="$emit('select')">{{ container.name }}<span v-if="container.init" class="badge">Init（初始化）</span></button></td>
      <td><EditField :section="section" field="IMAGE_NAME">{{ image.IMAGE_NAME }}</EditField></td>
      <td><EditField :section="section" field="IMAGE_TAG">{{ image.IMAGE_TAG || (digest ? '-' : 'latest（默认）') }}</EditField></td>
      <td>
        <div v-if="digest || draft" class="digest-tools" :class="{editable:draft,modified}">
          <button class="digest-toggle" :aria-expanded="expanded" :aria-label="`${container.name} 镜像摘要`"
            :title="digest || '填写镜像摘要'" @click="expanded=!expanded">
            <span>{{ digest.length>19 ? digest.slice(0,17)+'…' : digest || (modified ? '已解除锁定' : '可选') }}</span>
            <ChevronDown :size="14" />
          </button>
          <button v-if="digest" class="digest-copy" :aria-label="`复制 ${container.name} 镜像摘要`" :title="copyState || '复制完整摘要'" @click="copy">
            <Check v-if="copyState==='已复制'" :size="15" /><Copy v-else :size="15" />
          </button>
        </div>
        <template v-else>-</template>
      </td>
    </tr>
    <tr v-if="expanded && (digest || draft)" class="digest-detail">
      <td colspan="4"><div>
        <EditField :section="section" field="IMAGE_DIGEST"><code>{{ digest }}</code></EditField>
        <button v-if="draft && digest" class="button" :disabled="disabled" title="清空摘要" aria-label="清空摘要" @click="resolvePin(false)"><X :size="16" /></button>
      </div><small v-if="copyState && copyState!=='已复制'" role="alert">{{ copyState }}</small></td>
    </tr>
    <tr v-if="needsDigestChoice(edit,section)" class="digest-choice">
      <td colspan="4"><div>
        <LockKeyhole :size="15" /><span>标签已修改。保留原摘要将继续使用原镜像内容。</span>
        <button class="button" :disabled="disabled" @click="resolvePin(true)">保留摘要</button>
        <button class="button" :disabled="disabled" @click="resolvePin(false)">解除锁定</button>
      </div></td>
    </tr>
  </tbody>
</template>
