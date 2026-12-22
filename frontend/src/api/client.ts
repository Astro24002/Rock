export class ApiError extends Error {
  constructor(message: string, readonly status: number, readonly requestID = '', readonly operationID = '') {
    super(message)
  }
}

export interface Options {
  signal?: AbortSignal
  team?: string
  method?: 'GET' | 'POST' | 'PUT' | 'DELETE'
  body?: object
}

function idempotencyKey() {
  // Private HTTP origins lack randomUUID, but still support getRandomValues.
  if (crypto.randomUUID) return crypto.randomUUID()
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  return Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
}

export async function request<T>(path: string, {signal, team, method = 'GET', body}: Options = {}): Promise<T> {
  const headers = new Headers({Accept: 'application/json'})
  if (team) headers.set('X-Active-Team-Id', team)
  if (body) headers.set('Content-Type', 'application/json')
  if (method !== 'GET') {
    headers.set('X-Rock-CSRF', '1')
    if (team) headers.set('Idempotency-Key', idempotencyKey())
  }
  const url = team ? `/v1/teams/${encodeURIComponent(team)}${path}` : path
  const timeout = AbortSignal.timeout(30000)
  try {
    const res = await fetch(url, {method, headers, cache: 'no-store', mode: 'same-origin',
      signal: signal ? AbortSignal.any([signal, timeout]) : timeout, body: JSON.stringify(body)})
    signal?.throwIfAborted()
    if (res.status === 401) window.dispatchEvent(new Event('rock-session-expired'))
    const payload = res.status === 204 ? {} : await res.json()
    signal?.throwIfAborted()
    if (!res.ok) {
      const fallback = res.status === 403 ? '没有权限访问。' : res.status === 409 ? '数据已变化，请刷新后核对。' : '服务暂不可用。'
      throw new ApiError(payload?.error?.message || fallback, res.status,
        payload?.request_id || res.headers.get('X-Request-ID'), payload?.data?.operation_id)
    }
    if (method !== 'GET' && res.status !== 204 && !payload?.data) throw new ApiError('提交结果未知，请刷新核对。',0)
    return payload.data
  } catch (error) {
    signal?.throwIfAborted()
    if (error instanceof ApiError) throw error
    throw new ApiError(method === 'GET' ? '暂时无法读取数据。' : '提交结果未知，请刷新核对。', 0)
  }
}

export function message(error: unknown) {
  return error instanceof ApiError ? error.message : '操作失败，请稍后再试。'
}
