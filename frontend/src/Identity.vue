<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue'

const { registering } = defineProps<{ registering: boolean }>()
const mode = registering ? 'register' : 'login'
const action = registering ? '注册' : '登录'
document.title = `${action} · Rock`
const busy = ref(false)
const registration = ref(false)
const message = ref('')
const failed = ref(false)
const feedback = ref<HTMLElement>()
const password = ref<HTMLInputElement>()
const changing = ref(false)
const newPassword = ref<HTMLInputElement>()
const confirmation = ref<HTMLInputElement>()
let generation = 0

function notify(text: string, error = false) {
  message.value = text
  failed.value = error
  if (error) nextTick(() => feedback.value?.focus())
}

async function restore() {
  const serial = generation
  try {
    const response = await fetch('/v1/auth/session', { cache: 'no-store' })
    if (serial === generation && response.ok) location.replace('/workbench')
  } catch { /* The sign-in form remains available. */ }
}

async function checkRegistration() {
  try {
    const response = await fetch('/v1/auth/registration', {cache:'no-store', signal:AbortSignal.timeout(5000)})
    if (response.ok && (await response.json())?.data?.enabled === false) {
      registration.value = false
      if (registering) location.replace('/login')
      return
    }
  } catch { /* Older servers may not expose this setting. */ }
  registration.value = true
}

function clearPasswords() {
  if (password.value) password.value.value = ''
  if (newPassword.value) newPassword.value.value = ''
  if (confirmation.value) confirmation.value.value = ''
}

onMounted(() => {
  try {
    sessionStorage.removeItem('rock.control-plane.api-token')
    const notice = sessionStorage.getItem('rock.login.notice')
    sessionStorage.removeItem('rock.login.notice')
    if (notice === 'password-changed') notify('密码已更新，请重新登录。')
    if (notice === 'session-expired') notify('登录会话已失效，请重新登录。', true)
    if (notice === 'registered') notify('注册成功，请使用邮箱和密码登录。')
  } catch { /* Storage is optional. */ }
  window.addEventListener('pagehide', () => { generation++; clearPasswords() })
  window.addEventListener('pageshow', event => { if (event.persisted) { restore(); checkRegistration() } })
  checkRegistration()
  restore()
})

const errors: Record<string, string> = {
  INVALID_CREDENTIALS: '账号或密码不正确。',
  LOGIN_RATE_LIMITED: '尝试过多，请稍后再试。',
  ACCOUNT_EXISTS: '此邮箱已注册，请直接登录。',
  REGISTRATION_DISABLED: '自助注册已关闭。',
  INVALID_COMMAND: '请检查输入；密码需为 6 至 72 字节。',
  INVALID_ORIGIN: '请求来源与平台地址不一致，请使用平台配置的访问地址。',
  LOGIN_UNAVAILABLE: '登录服务暂时不可用，请稍后再试。',
}

async function submit(event: Event) {
  if (busy.value || !password.value) return
  const candidate = changing.value ? newPassword.value?.value ?? '' : password.value.value
  if (changing.value && candidate === password.value.value) return notify('新密码不能与初始密码相同。', true)
  if ((registering || changing.value) && candidate !== confirmation.value?.value) {
    notify('两次输入的密码不一致。', true)
    return
  }
  const size = new TextEncoder().encode(candidate).length
  if ((registering || changing.value) && (size < 6 || size > 72)) return notify('密码需为 6 至 72 字节。', true)
  const body = JSON.stringify(Object.fromEntries(new FormData(event.currentTarget as HTMLFormElement)))
  clearPasswords()
  const serial = ++generation
  busy.value = true
  notify('')
  try {
    const response = await fetch(`/v1/auth/${mode}`, {
      method: 'POST', body, headers: { 'Content-Type': 'application/json', 'X-Rock-CSRF': '1' },
    })
    if (serial !== generation) return
    if (!response.ok) {
      const payload = await response.json()
      if (!registering && payload.error?.code === 'PASSWORD_CHANGE_REQUIRED') {
        changing.value = true
        document.title = '首次登录 · Rock'
        notify('首次登录需要修改密码，请再次输入初始密码并设置新密码。')
        nextTick(() => password.value?.focus())
        return
      }
      return notify(errors[payload.error?.code] || `${action}失败，请稍后重试。`, true)
    }
    if (registering) {
      try { sessionStorage.setItem('rock.login.notice', 'registered') } catch { /* optional */ }
    }
    location.replace(registering ? '/login' : '/workbench')
  } catch {
    notify('暂时无法连接账号服务，请稍后重试。', true)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="login-content">
    <div class="brand login-brand"><span class="brand-mark" aria-hidden="true">R</span><strong>Rock</strong></div>
    <h1>{{ changing ? '首次登录 · 修改密码' : `${action} Rock` }}</h1>
    <form v-if="!registering || registration" :id="`${mode}-form`" class="login-form" method="post" :action="`/v1/auth/${mode}`" @submit.prevent="submit">
      <div v-if="registering" class="field">
        <label for="register-name">显示名称</label>
        <input id="register-name" name="display_name" required maxlength="200" autocomplete="nickname">
      </div>
      <div class="field">
        <label :for="`${mode}-email`">{{ registering ? '邮箱' : '账号或邮箱' }}</label>
        <input :id="`${mode}-email`" :type="registering ? 'email' : 'text'" name="email" :readonly="changing" required maxlength="320" autocomplete="username" autocapitalize="none" spellcheck="false">
      </div>
      <div class="field">
        <label :for="`${mode}-password`">{{ changing ? '初始密码' : '密码' }}</label>
        <input :id="`${mode}-password`" ref="password" type="password" name="password" required maxlength="72"
          :autocomplete="registering ? 'new-password' : 'current-password'" :aria-describedby="registering ? 'register-password-help' : undefined">
        <span v-if="registering" id="register-password-help" class="field-help">6 至 72 字节</span>
      </div>
      <template v-if="changing">
        <div class="field">
          <label for="login-new-password">新密码</label>
          <input id="login-new-password" ref="newPassword" type="password" name="new_password" required maxlength="72" autocomplete="new-password" aria-describedby="login-password-help">
          <span id="login-password-help" class="field-help">6 至 72 字节，不能与初始密码相同</span>
        </div>
        <div class="field">
          <label for="login-confirm">确认新密码</label>
          <input id="login-confirm" ref="confirmation" type="password" required maxlength="72" autocomplete="new-password">
        </div>
      </template>
      <div v-if="registering" class="field">
        <label for="register-confirm">确认密码</label>
        <input id="register-confirm" ref="confirmation" type="password" required maxlength="72" autocomplete="new-password">
      </div>
      <div id="login-feedback" ref="feedback" class="inline-feedback" :class="failed ? 'error' : 'success'" role="status" tabindex="-1" :hidden="!message">{{ message }}</div>
      <button id="login-submit" class="button primary" type="submit" :disabled="busy" :aria-busy="busy">{{ busy ? `正在${action}…` : changing ? '修改密码并登录' : action }}</button>
    </form>
    <a v-if="changing" class="auth-switch-link" href="/login">返回登录</a>
    <a v-else-if="registering || registration" class="auth-switch-link" :href="registering ? '/login' : '/register'">{{ registering ? '已有账号，去登录' : '注册账号' }}</a>
  </div>
</template>
