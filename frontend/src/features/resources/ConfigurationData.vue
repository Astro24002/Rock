<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { Copy, EyeOff, KeyRound, LockKeyhole, RefreshCw, X } from '@lucide/vue'
import { ApiError, message } from '../../api/client'
import { copyText } from '../../app/clipboard'
import { useSession } from '../../app/session'
import ResourceSection from './ResourceSection.vue'

interface Config {
  resource_version:string
  type?:string
  data?:Record<string,string>
  binary_data?:Record<string,string>
}
interface Captcha { challenge:string; captcha_png:string }
interface FieldValue { value:string; binary:boolean }

const props = defineProps<{path:string; name:string; secret:boolean}>()
const session = useSession()
const config = shallowRef<Config>()
const fields = computed(() => [
  ...Object.entries(config.value?.data || {}).map(([key,value]) => ({key,value,binary:false})),
  ...Object.entries(config.value?.binary_data || {}).map(([key,value]) => ({key,value,binary:true})),
])
const error = ref(''), feedback = ref(''), copying = ref('')
const dialog = ref<HTMLDialogElement>()
const key = ref(''), password = ref(''), code = ref(''), busy = ref(false)
const proof = shallowRef<Captcha>()
const revealed = shallowRef<FieldValue & {key:string}>()
let revision = 0, hideTimer = 0, noticeTimer = 0

function hide() {
  revealed.value = undefined
  copying.value = ''
  clearTimeout(hideTimer)
  clearTimeout(noticeTimer)
}

function close() {
  revision++
  dialog.value?.close()
  busy.value = false
  proof.value = undefined
  key.value = password.value = code.value = feedback.value = ''
}

function clear() {
  hide()
  close()
}
function visibility() { if (document.hidden) clear() }
if (props.secret) {
  document.addEventListener('visibilitychange',visibility)
  window.addEventListener('pagehide',clear)
  session.signal.addEventListener('abort',clear,{once:true})
}
onBeforeUnmount(() => {
  clear()
  document.removeEventListener('visibilitychange',visibility)
  window.removeEventListener('pagehide',clear)
  session.signal.removeEventListener('abort',clear)
})

async function load() {
  error.value = ''
  try { config.value = await session.api<Config>(props.path+'/details') }
  catch (cause) { error.value = message(cause) }
}
load()

const target = () => ({key:key.value, resource_version:config.value?.resource_version})
async function challenge() {
  const request = ++revision
  proof.value = undefined
  code.value = ''
  busy.value = true
  try {
    const data = await session.api<Captcha>(props.path+'/challenge',{method:'POST',body:target()})
    if (revision===request) proof.value = data
  } catch (cause) {
    if (revision===request) feedback.value = cause instanceof ApiError && cause.status===429 ? '请求过于频繁，请稍后重试。' : message(cause)
  } finally { if (revision===request) busy.value = false }
}
function open(field:string) {
  clear()
  key.value = field
  dialog.value?.showModal()
  challenge()
}
async function verify() {
  if (busy.value || !proof.value) return
  const request = ++revision
  busy.value = true
  const body = {...target(),challenge:proof.value.challenge,captcha:code.value,password:password.value}
  password.value = code.value = feedback.value = ''
  proof.value = undefined
  try {
    const data = await session.api<FieldValue>(props.path+'/reveal',{method:'POST',body})
    if (request!==revision || document.hidden) return
    revealed.value = {...data,key:body.key}
    close()
    hideTimer = window.setTimeout(hide,30000)
  } catch (cause) {
    if (request!==revision) return
    feedback.value = cause instanceof ApiError && cause.status===429 ? '请求过于频繁，请稍后重试。' : message(cause)
    busy.value = false
    if (cause instanceof ApiError && cause.status===422) challenge()
  }
}

async function copy(field:string,value:string) {
  const current = revealed.value
  let notice = '已复制'
  try { await copyText(value) } catch { notice = '复制失败，请手动选取' }
  if (current!==revealed.value) return
  copying.value = field+':'+notice
  clearTimeout(noticeTimer)
  noticeTimer = window.setTimeout(()=>{ copying.value = '' },2000)
}
</script>

<template>
  <ResourceSection :icon="KeyRound" name="Data" label="数据" :count="config && fields.length" :context="config?.type">
    <p v-if="error" role="alert">{{ error }} <button class="button" @click="load">重试</button></p>
    <p v-else-if="!config" role="status">正在读取字段…</p>
    <p v-else-if="!fields.length">暂无数据。</p>
    <dl v-else class="configuration-fields">
      <div v-for="field in fields" :key="field.key">
        <dt>{{ field.key }}</dt>
        <dd>
          <button v-if="secret && revealed?.key!==field.key" class="masked-field" :aria-label="`查看 ${field.key} 的值`" title="验证身份后查看" @click="open(field.key)">
            <LockKeyhole :size="13" />已隐藏
          </button>
          <template v-else>
            <div class="configuration-value">
              <small v-if="field.binary">binaryData · Base64</small>
              <small v-if="revealed?.binary">二进制 · HEX</small>
              <pre v-if="revealed?.value ?? field.value">{{ revealed?.value ?? field.value }}</pre><small v-else>空值</small>
            </div>
            <span v-if="copying.startsWith(field.key+':')" role="status">{{ copying.slice(field.key.length+1) }}</span>
            <button class="button" :aria-label="`复制 ${field.key} 的值`" title="复制字段值" @click="copy(field.key,revealed?.value ?? field.value)"><Copy :size="15" /></button>
            <button v-if="secret" class="button" :aria-label="`隐藏 ${field.key} 的值`" title="立即隐藏" @click="hide"><EyeOff :size="15" /></button>
          </template>
        </dd>
      </div>
    </dl>
  </ResourceSection>
  <dialog v-if="secret" ref="dialog" class="admin-dialog secret-dialog" aria-label="验证身份" @cancel.prevent="close">
    <form @submit.prevent="verify">
      <header><h2>验证身份</h2><button type="button" class="button" aria-label="关闭" @click="close"><X :size="16" /></button></header>
      <p>Secret <code>{{ name }}</code> / <code>{{ key }}</code></p>
      <label>登录密码<input v-model="password" type="password" autocomplete="current-password" autofocus required /></label>
      <div class="field-captcha">
        <label>图形验证码<input v-model="code" inputmode="numeric" autocomplete="off" maxlength="5" pattern="[0-9]{5}" required /></label>
        <button type="button" title="更换验证码" aria-label="更换验证码" :disabled="busy" @click="challenge">
          <img v-if="proof" :src="`data:image/png;base64,${proof.captcha_png}`" width="150" height="48" alt="验证码" />
          <RefreshCw :size="15" />
        </button>
      </div>
      <p v-if="feedback" role="alert">{{ feedback }}</p>
      <div class="dialog-actions"><button class="button" type="button" @click="close">取消</button><button class="button primary" :disabled="busy || !proof">验证并查看</button></div>
    </form>
  </dialog>
</template>
