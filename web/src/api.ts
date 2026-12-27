export type WechatStatus = {
  logged_in: boolean
  login_pending: boolean
  user_id: string
  account_id: string
  base_url: string
  context_tokens: number
  saved_at: string
  last_updates: string
  last_error: string
  login: { qrcode: string; url: string; status: string; started: string } | null
}

export type APIKey = {
  id: number
  name: string
  key_hint: string
  prefix: string
  enabled: boolean
  rate_limit: number
  record: boolean
  note: string
  created_at: string
  last_used_at: string
}

export type Settings = {
  record_enabled: boolean
  max_records: number
  default_rate_limit: number
  prefix_separator: string
  webhook_public_url: string
  markdown_render: boolean
}

export type Message = {
  id: number
  key_id: number
  key_name: string
  msgtype: string
  content: string
  source_ip: string
  errcode: number
  errmsg: string
  duration_ms: number
  created_at: string
}

export type StatusResponse = {
  ok: boolean
  wechat: WechatStatus
  version: string
  settings: Settings
  keys_count: number
  admin_token_required: boolean
}

export class Unauthorized extends Error {}

export async function api<T>(path: string, init: RequestInit = {}): Promise<T> {
  const token = localStorage.getItem('wn_admin_token') || ''
  const headers: Record<string, string> = {
    ...(init.body ? { 'Content-Type': 'application/json' } : {}),
    ...(token ? { 'X-Admin-Token': token } : {}),
    ...((init.headers as Record<string, string>) || {}),
  }
  const res = await fetch(path, { ...init, headers })
  if (res.status === 401) throw new Unauthorized('需要管理令牌')
  let data: unknown
  try {
    data = await res.json()
  } catch {
    throw new Error(`HTTP ${res.status}`)
  }
  if (!res.ok) throw new Error((data as { error?: string }).error || `HTTP ${res.status}`)
  return data as T
}

export const post = <T,>(path: string, body: unknown): Promise<T> =>
  api<T>(path, { method: 'POST', body: JSON.stringify(body) })

export const patch = <T,>(path: string, body: unknown): Promise<T> =>
  api<T>(path, { method: 'PATCH', body: JSON.stringify(body) })

export const del = <T,>(path: string): Promise<T> => api<T>(path, { method: 'DELETE' })
