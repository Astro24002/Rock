import { reactive, ref, watch } from 'vue'
import { request } from './api/client'

type Branding = { name: string; logo_url?: string; favicon_url?: string }
type Announcement = { text: string; level: 'info' | 'warning' | 'error'; dismissible: boolean; ends_at?: string }
type Bulletin = { user_id: string; version: number; announcement?: Announcement; server_time: string; next_start?: string }

export const brand = reactive<Branding>({name: 'Rock'})

export async function loadBranding() {
  const css = document.createElement('link')
  css.rel = 'stylesheet'
  css.href = '/platform-settings.css'
  document.head.append(css)
  try {
    const data = await request<Branding>('/v1/branding')
    if (data.name) brand.name = data.name
    if (data.logo_url?.startsWith('/v1/branding/logo?')) brand.logo_url = data.logo_url
    if (data.favicon_url?.startsWith('/v1/branding/favicon?')) {
      const icon = document.createElement('link')
      icon.rel = 'icon'
      icon.href = data.favicon_url
      document.head.append(icon)
    }
  } catch { /* A failed brand lookup must not block sign-in. */ }
}

export function useAnnouncement(userID: () => string | undefined) {
  const announcement = ref<Announcement>()
  let key = '', dismissed = ''
  function dismiss() {
    dismissed = key
    announcement.value = undefined
    try { localStorage.setItem(key, '1') } catch { /* Retain this page's choice. */ }
  }
  watch(userID, (id, _, cleanup) => {
    announcement.value = undefined
    if (!id) return
    const controller = new AbortController()
    const {signal} = controller
    let timer = 0, expiry = 0
    function stop() {
      controller.abort()
      window.clearTimeout(timer)
      window.clearTimeout(expiry)
      announcement.value = undefined
    }
    async function refresh() {
      let delay = 60000
      try {
        const data = await request<Bulletin>('/v1/me/announcement', {signal})
        if (signal.aborted || data.user_id !== id) return stop()
        const a = data.announcement
        key = `rock.announcement.${id}.${data.version}`
        try { if (localStorage.getItem(key) === '1') dismissed = key } catch { /* optional */ }
        announcement.value = a?.dismissible && dismissed === key ? undefined : a
        const next = a?.ends_at || data.next_start
        window.clearTimeout(expiry)
        if (next) {
          const remaining = Math.max(0, Date.parse(next) - Date.parse(data.server_time))
          delay = Math.min(delay, remaining + 50)
          if (a && remaining < 2147483647) expiry = window.setTimeout(() => { announcement.value = undefined }, remaining)
        }
      } catch { announcement.value = undefined }
      if (!signal.aborted) timer = window.setTimeout(refresh, delay)
    }
    window.addEventListener('pagehide', stop, {signal})
    window.addEventListener('rock-session-expired', stop, {signal})
    cleanup(stop)
    refresh()
  }, {immediate: true})
  return {announcement, dismiss}
}
