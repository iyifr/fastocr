import { Fragment, useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, api, type ApiKey, type RequestLog } from '../api'

const POLL_MS = 2000
const PAGE = 50
const KEEP = 500

type StatusFilter = 'all' | 'ok' | 'error'

const ENDPOINT: Record<string, string> = {
  '/ocr/general/upload': 'Image upload',
  '/ocr/general': 'Image (base64)',
  '/document/ocr': 'PDF / PPTX',
  '/ocr': 'SIM (base64)',
  '/ocr/upload': 'SIM upload',
  '/ocr/quality': 'Quality check',
}

function size(n: number) {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

function ago(ms: number, now: number) {
  const s = Math.max(0, Math.round((now - ms) / 1000))
  if (s < 60) return `${s}s ago`
  if (s < 3600) return `${Math.floor(s / 60)}m ago`
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`
  return new Date(ms).toLocaleDateString()
}

function outcome(r: RequestLog) {
  if (r.status >= 300) return r.error || `HTTP ${r.status}`
  if (r.pages != null) return `${r.pages} page${r.pages === 1 ? '' : 's'}`
  if (r.lines != null) return `${r.lines} line${r.lines === 1 ? '' : 's'}`
  return 'OK'
}

export function RequestLogTable({ keys, onActivity }: { keys: ApiKey[]; onActivity: () => void }) {
  const [rows, setRows] = useState<RequestLog[]>([])
  const [keyFilter, setKeyFilter] = useState('')
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all')
  const [live, setLive] = useState(true)
  const [open, setOpen] = useState<string | null>(null)
  const [fresh, setFresh] = useState<Set<string>>(new Set())
  const [error, setError] = useState('')
  const [hasMore, setHasMore] = useState(false)
  const [loadingOlder, setLoadingOlder] = useState(false)
  const [now, setNow] = useState(Date.now())
  const newest = useRef(0)
  const onActivityRef = useRef(onActivity)
  onActivityRef.current = onActivity

  const query = useCallback(
    (params: Record<string, string | number>) => {
      const q = new URLSearchParams({ limit: String(PAGE), ...Object.fromEntries(Object.entries(params).map(([k, v]) => [k, String(v)])) })
      if (keyFilter) q.set('key', keyFilter)
      return api<{ requests: RequestLog[] }>(`/v1/requests?${q}`).then((r) => r.requests)
    },
    [keyFilter],
  )

  // Initial load whenever the key filter changes.
  useEffect(() => {
    let cancelled = false
    newest.current = 0
    setRows([])
    setOpen(null)
    query({}).then(
      (r) => {
        if (cancelled) return
        setRows(r)
        setHasMore(r.length === PAGE)
        newest.current = r[0]?.seq ?? 0
        setError('')
      },
      (e) => !cancelled && setError(e instanceof ApiError ? e.message : 'Could not load requests.'),
    )
    return () => {
      cancelled = true
    }
  }, [query])

  // Live tail: poll for rows newer than the newest one we have.
  useEffect(() => {
    if (!live) return
    let busy = false
    const tick = async () => {
      if (busy || document.hidden) return
      busy = true
      try {
        const r = await query({ after: newest.current, limit: 200 })
        setError('')
        if (r.length === 0) return
        newest.current = r[0].seq
        setRows((prev) => [...r, ...prev].slice(0, KEEP))
        const ids = new Set(r.map((x) => x.id))
        setFresh(ids)
        setTimeout(() => setFresh((cur) => (cur === ids ? new Set() : cur)), 1500)
        onActivityRef.current()
      } catch (e) {
        setError(e instanceof ApiError ? e.message : 'Lost connection, retrying…')
      } finally {
        busy = false
      }
    }
    const id = setInterval(tick, POLL_MS)
    return () => clearInterval(id)
  }, [live, query])

  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), 5000)
    return () => clearInterval(id)
  }, [])

  async function loadOlder() {
    const oldest = rows[rows.length - 1]
    if (!oldest) return
    setLoadingOlder(true)
    try {
      const r = await query({ before: oldest.seq })
      setRows((prev) => [...prev, ...r])
      setHasMore(r.length === PAGE)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Could not load older requests.')
    } finally {
      setLoadingOlder(false)
    }
  }

  const shown = rows.filter((r) => (statusFilter === 'all' ? true : statusFilter === 'ok' ? r.status < 300 : r.status >= 300))
  const okCount = rows.filter((r) => r.status < 300).length
  const durations = rows.filter((r) => r.status < 300).map((r) => r.duration_ms).sort((a, b) => a - b)
  const p50 = durations.length ? durations[Math.floor(durations.length / 2)] : null

  return (
    <section style={{ marginTop: 48 }}>
      <div className="row spread">
        <h2 style={{ margin: 0 }}>Requests</h2>
        <div className="row small">
          <span className="muted" aria-live="polite">
            {live ? '● Live, updates every 2s' : '❚❚ Paused'}
          </span>
          <button className="secondary" onClick={() => setLive((v) => !v)}>
            {live ? 'Pause' : 'Resume'}
          </button>
        </div>
      </div>

      <div className="row small" style={{ marginTop: 12 }}>
        <label style={{ flexDirection: 'row', alignItems: 'center' }}>
          Key
          <select value={keyFilter} onChange={(e) => setKeyFilter(e.target.value)}>
            <option value="">All keys</option>
            {keys.map((k) => (
              <option key={k.id} value={k.id}>
                {k.name}
              </option>
            ))}
          </select>
        </label>
        <label style={{ flexDirection: 'row', alignItems: 'center' }}>
          Status
          <select value={statusFilter} onChange={(e) => setStatusFilter(e.target.value as StatusFilter)}>
            <option value="all">All</option>
            <option value="ok">Success</option>
            <option value="error">Errors</option>
          </select>
        </label>
        {rows.length > 0 && (
          <span className="muted">
            Last {rows.length}: {Math.round((okCount / rows.length) * 100)}% success
            {p50 != null && <> · median {p50} ms</>}
          </span>
        )}
      </div>

      {error && <p className="error small">{error}</p>}

      {shown.length === 0 ? (
        <p className="muted">
          {rows.length === 0
            ? 'No requests yet. Calls made with your keys show up here within a couple of seconds.'
            : 'No requests match this filter.'}
        </p>
      ) : (
        <table>
          <thead>
            <tr>
              <th>Time</th>
              <th>Status</th>
              <th>Request</th>
              <th>Key</th>
              <th>File</th>
              <th>Size</th>
              <th>Duration</th>
              <th>Result</th>
            </tr>
          </thead>
          <tbody>
            {shown.map((r) => (
              <Fragment key={r.id}>
                <tr
                  onClick={() => setOpen(open === r.id ? null : r.id)}
                  style={{ cursor: 'pointer', background: fresh.has(r.id) ? '#f4f7fe' : undefined, transition: 'background 1s' }}
                  aria-expanded={open === r.id}
                >
                  <td title={new Date(r.at).toLocaleString()}>{ago(r.at, now)}</td>
                  <td>
                    <span className={r.status < 300 ? 'badge ok' : 'badge bad'}>{r.status}</span>
                  </td>
                  <td>
                    <code>{r.method}</code> {ENDPOINT[r.path] ?? r.path}
                  </td>
                  <td>{r.key_name || <span className="muted">revoked</span>}</td>
                  <td className="small">{r.file_name || <span className="muted">—</span>}</td>
                  <td>{size(r.req_bytes)}</td>
                  <td>{r.duration_ms} ms</td>
                  <td className={r.status >= 300 ? 'error small' : 'small'}>{outcome(r)}</td>
                </tr>
                {open === r.id && (
                  <tr>
                    <td colSpan={8}>
                      <Details r={r} />
                    </td>
                  </tr>
                )}
              </Fragment>
            ))}
          </tbody>
        </table>
      )}

      {hasMore && (
        <div className="row" style={{ marginTop: 12 }}>
          <button className="secondary" onClick={loadOlder} disabled={loadingOlder}>
            {loadingOlder ? 'Loading…' : 'Load older'}
          </button>
        </div>
      )}
    </section>
  )
}

function Details({ r }: { r: RequestLog }) {
  const fields: [string, string][] = [
    ['Request ID', r.id],
    ['Time', new Date(r.at).toISOString()],
    ['Endpoint', `${r.method} ${r.path}`],
    ['Status', String(r.status)],
    ['Duration', `${r.duration_ms} ms`],
    ['API key', `${r.key_name || '(revoked)'} · focr_live_${r.key_id}_…`],
    ['Request body', `${size(r.req_bytes)}${r.content_type ? ` · ${r.content_type}` : ''}`],
    ['File', r.file_name || '—'],
    ['Response body', size(r.resp_bytes)],
    ['Result', outcome(r)],
    ['Client IP', r.ip || '—'],
    ['User agent', r.user_agent || '—'],
  ]
  return (
    <pre className="code" style={{ margin: 0, whiteSpace: 'pre-wrap' }}>
      {fields.map(([k, v]) => `${k.padEnd(14)} ${v}`).join('\n')}
    </pre>
  )
}
