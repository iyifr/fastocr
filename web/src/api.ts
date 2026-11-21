export const API_URL: string = import.meta.env.VITE_API_URL ?? 'https://fastocr.fly.dev'

export type User = { id: string; email: string; created_at: number }
export type ApiKey = {
  id: string
  name: string
  preview: string
  created_at: number
  last_used_at: number | null
  request_count: number
}

export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

// All dashboard calls go through same-origin /api so the HttpOnly session
// cookie is first-party (Vercel rewrites /api/* to the Fly app).
export async function api<T>(path: string, init: { method?: string; body?: unknown } = {}): Promise<T> {
  const hasBody = init.body !== undefined
  const res = await fetch(`/api${path}`, {
    method: init.method ?? 'GET',
    credentials: 'same-origin',
    headers: hasBody ? { 'Content-Type': 'application/json' } : undefined,
    body: hasBody ? JSON.stringify(init.body) : undefined,
  })
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    const retry = res.headers.get('Retry-After')
    const msg = res.status === 429 && retry ? `Too many attempts. Try again in ${retry}s.` : data.message
    throw new ApiError(res.status, data.error ?? 'error', msg ?? res.statusText)
  }
  return data as T
}

export type RequestLog = {
  seq: number
  id: string
  key_id: string
  key_name: string
  at: number // unix ms
  method: string
  path: string
  status: number
  duration_ms: number
  req_bytes: number
  resp_bytes: number
  content_type: string
  file_name: string
  ip: string
  user_agent: string
  error: string
  lines: number | null
  pages: number | null
}
