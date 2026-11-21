import { Link } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { API_URL, ApiError, api, type User } from '../api'

type Mode = 'image' | 'document'

const MODES: Record<Mode, { label: string; path: string; accept: string; sample: string; sampleName: string; hint: string }> = {
  image: {
    label: 'Image',
    path: '/ocr/general/upload',
    accept: 'image/jpeg,image/png',
    sample: '/sample-receipt.png',
    sampleName: 'sample-receipt.png',
    hint: 'JPEG or PNG',
  },
  document: {
    label: 'PDF / PPTX',
    path: '/document/ocr',
    accept: 'application/pdf,.pdf,.pptx,application/vnd.openxmlformats-officedocument.presentationml.presentation',
    sample: '/sample-report.pdf',
    sampleName: 'sample-report.pdf',
    hint: 'PDF or PPTX, up to 50 MB',
  },
}

type Result = { status: number; ms: number; ocrMs: number | null; cache: string | null; body: unknown; retryAfter: string | null }

// Server-Timing: "hash;dur=1.2, ocr;dur=410.5" -> 410.5
function serverOcrMs(header: string | null): number | null {
  const m = header?.match(/(?:^|,)\s*ocr(?:;[^,]*)?;dur=([\d.]+)/)
  return m ? Number(m[1]) : null
}

const KEY_STORAGE = 'fastocr.playground.key'
const KEY_SHAPE = /^focr_live_[0-9a-f]{16}_[0-9a-f]{64}$/

export function Playground() {
  const [mode, setMode] = useState<Mode>('image')
  const [key, setKey] = useState(() => sessionStorage.getItem(KEY_STORAGE) ?? '')
  const [file, setFile] = useState<File | null>(null)
  const [preview, setPreview] = useState<string | null>(null)
  const [running, setRunning] = useState(false)
  const [result, setResult] = useState<Result | null>(null)
  const [failure, setFailure] = useState<string | null>(null)
  const [showRaw, setShowRaw] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [user, setUser] = useState<User | null>(null)
  const [creatingKey, setCreatingKey] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const m = MODES[mode]

  useEffect(() => {
    api<{ user: User }>('/v1/me').then((r) => setUser(r.user), () => setUser(null))
  }, [])

  useEffect(() => {
    if (key) sessionStorage.setItem(KEY_STORAGE, key)
    else sessionStorage.removeItem(KEY_STORAGE)
  }, [key])

  useEffect(() => {
    if (!file || !file.type.startsWith('image/')) return setPreview(null)
    const url = URL.createObjectURL(file)
    setPreview(url)
    return () => URL.revokeObjectURL(url)
  }, [file])

  function switchMode(next: Mode) {
    setMode(next)
    setFile(null)
    setResult(null)
    setFailure(null)
  }

  async function useSample() {
    const res = await fetch(m.sample)
    const blob = await res.blob()
    setFile(new File([blob], m.sampleName, { type: blob.type }))
    setResult(null)
  }

  async function createKey() {
    setCreatingKey(true)
    setFailure(null)
    try {
      const r = await api<{ secret: string }>('/v1/keys', { method: 'POST', body: { name: 'docs playground' } })
      setKey(r.secret)
    } catch (e) {
      setFailure(e instanceof ApiError ? e.message : 'Could not create a key.')
    } finally {
      setCreatingKey(false)
    }
  }

  async function run() {
    if (!file) return
    setRunning(true)
    setResult(null)
    setFailure(null)
    const form = new FormData()
    form.append('file', file)
    const started = performance.now()
    try {
      // Straight to the API, not through the site's /api rewrite: the extra
      // proxy hop roughly doubled upload time for multi-MB images.
      const res = await fetch(`${API_URL}${m.path}`, {
        method: 'POST',
        headers: { Authorization: `Bearer ${key.trim()}` },
        body: form,
      })
      const text = await res.text()
      let body: unknown = text
      try {
        body = JSON.parse(text)
      } catch {
        // Non-JSON (e.g. a proxy error page); show it as text.
      }
      setResult({
        status: res.status,
        ms: Math.round(performance.now() - started),
        ocrMs: serverOcrMs(res.headers.get('Server-Timing')),
        cache: res.headers.get('X-Cache'),
        body,
        retryAfter: res.headers.get('Retry-After'),
      })
    } catch {
      setFailure('Network error: the request did not reach the API.')
    } finally {
      setRunning(false)
    }
  }

  const keyLooksWrong = key.trim() !== '' && !KEY_SHAPE.test(key.trim())
  const curl = `curl ${API_URL}${m.path} \\\n  -H "Authorization: Bearer $FASTOCR_KEY" \\\n  -F file=@${file?.name ?? (mode === 'image' ? 'photo.jpg' : 'report.pdf')}`

  return (
    <section className="playground" aria-label="Try it out">
      <div className="tabs" role="tablist">
        {(Object.keys(MODES) as Mode[]).map((k) => (
          <button key={k} role="tab" aria-selected={mode === k} className={mode === k ? 'tab active' : 'tab'} onClick={() => switchMode(k)}>
            {MODES[k].label}
          </button>
        ))}
      </div>

      <div className="pg-body stack">
        <label>
          API key
          <input
            type="password"
            autoComplete="off"
            spellCheck={false}
            placeholder="focr_live_…"
            value={key}
            onChange={(e) => setKey(e.target.value)}
          />
        </label>
        <p className="muted small">
          {user ? (
            <>
              Signed in as {user.email}.{' '}
              <button className="link" onClick={createKey} disabled={creatingKey}>
                {creatingKey ? 'Creating…' : 'Create a playground key'}
              </button>{' '}
              (revoke it any time on the <Link to="/dashboard">dashboard</Link>).
            </>
          ) : (
            <>
              <Link to="/login">Sign in</Link> to create a key. It's kept in this tab only and sent straight to the API.
            </>
          )}
        </p>
        {keyLooksWrong && <p className="error small">That doesn't look like a fastocr key (focr_live_…).</p>}

        <div
          className={dragging ? 'drop dragging' : 'drop'}
          onClick={() => input.current?.click()}
          onDragOver={(e) => {
            e.preventDefault()
            setDragging(true)
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={(e) => {
            e.preventDefault()
            setDragging(false)
            const f = e.dataTransfer.files[0]
            if (f) {
              setFile(f)
              setResult(null)
            }
          }}
          role="button"
          tabIndex={0}
          onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && input.current?.click()}
        >
          <input
            ref={input}
            type="file"
            accept={m.accept}
            hidden
            onChange={(e) => {
              setFile(e.target.files?.[0] ?? null)
              setResult(null)
              e.target.value = ''
            }}
          />
          {file ? (
            <span>
              <strong>{file.name}</strong> <span className="muted">· {(file.size / 1024).toFixed(0)} KB</span>
            </span>
          ) : (
            <span className="muted">Drop a file here or click to choose ({m.hint})</span>
          )}
        </div>

        <div className="row">
          <button onClick={run} disabled={!file || !key.trim() || running}>
            {running ? 'Running…' : 'Run OCR'}
          </button>
          <button className="secondary" onClick={useSample}>
            Use sample {mode === 'image' ? 'receipt' : 'PDF'}
          </button>
        </div>

        {failure && <p className="error">{failure}</p>}

        {(preview || result) && (
          <div className={preview ? 'pg-output split' : 'pg-output'}>
            {preview && <img src={preview} alt="Uploaded preview" className="pg-preview" />}
            {result && <ResultView result={result} showRaw={showRaw} onToggleRaw={() => setShowRaw((v) => !v)} />}
          </div>
        )}

        <details>
          <summary className="muted small">Same request with curl</summary>
          <pre className="code">{curl}</pre>
        </details>
      </div>
    </section>
  )
}

function ResultView({ result, showRaw, onToggleRaw }: { result: Result; showRaw: boolean; onToggleRaw: () => void }) {
  const body = (typeof result.body === 'object' && result.body !== null ? result.body : {}) as {
    lines?: string[]
    pages?: { page: number; lines: string[] }[]
    content_ok?: boolean
    error?: string
    message?: string
    detail?: string
  }
  const ok = result.status === 200
  const pages = body.pages ?? (body.lines ? [{ page: 0, lines: body.lines }] : [])
  const lineCount = pages.reduce((n, p) => n + (p.lines?.length ?? 0), 0)

  return (
    <div className="stack pg-result">
      <div className="row small">
        <span className={ok ? 'badge ok' : 'badge bad'}>{result.status}</span>
        <span className="muted">{result.ms} ms round trip</span>
        {result.cache === 'HIT' ? (
          <span className="muted">· cached result</span>
        ) : (
          result.ocrMs !== null && (
            <span className="muted" title="Time spent on OCR in the API. The rest is upload and network.">
              · OCR {Math.round(result.ocrMs)} ms · network {Math.max(0, result.ms - Math.round(result.ocrMs))} ms
            </span>
          )
        )}
        {ok && <span className="muted">· {lineCount} lines</span>}
        <button className="link small" onClick={onToggleRaw}>
          {showRaw ? 'Show text' : 'Show JSON'}
        </button>
      </div>
      {showRaw || !ok ? (
        <>
          {!ok && <p className="error small">{explain(result, body)}</p>}
          <pre className="code">{typeof result.body === 'string' ? result.body : JSON.stringify(result.body, null, 2)}</pre>
        </>
      ) : lineCount === 0 ? (
        <p className="muted">No text found. Try a sharper or larger image.</p>
      ) : (
        pages.map((p) => (
          <div key={p.page}>
            {p.page > 0 && <div className="muted small">Page {p.page}</div>}
            <pre className="code lines">{p.lines.join('\n')}</pre>
          </div>
        ))
      )}
    </div>
  )
}

function explain(result: Result, body: { error?: string; message?: string; detail?: string }): string {
  if (result.status === 429) return `Rate limited. Retry in ${result.retryAfter ?? '1'}s.`
  if (result.status === 504) return 'The file took too long to process.'
  if (result.status === 413) return 'File is over 50 MB.'
  return body.message ?? body.detail ?? `Request failed with ${result.status}.`
}
