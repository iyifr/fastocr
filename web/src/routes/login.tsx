import { useState, type FormEvent } from 'react'
import { createFileRoute, useNavigate } from '@tanstack/react-router'
import { ApiError, api } from '../api'

export const Route = createFileRoute('/login')({ component: Login })

function Login() {
  const navigate = useNavigate()
  const [step, setStep] = useState<'email' | 'code'>('email')
  const [email, setEmail] = useState('')
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function run(fn: () => Promise<void>) {
    setBusy(true)
    setError('')
    try {
      await fn()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Network error, try again.')
    } finally {
      setBusy(false)
    }
  }

  const sendCode = (e?: FormEvent) => {
    e?.preventDefault()
    return run(async () => {
      await api('/v1/auth/start', { method: 'POST', body: { email } })
      setStep('code')
    })
  }

  const verify = (e: FormEvent) => {
    e.preventDefault()
    return run(async () => {
      await api('/v1/auth/verify', { method: 'POST', body: { email, code } })
      await navigate({ to: '/dashboard' })
    })
  }

  return (
    <section className="narrow">
      <h1>Sign in</h1>
      <p className="muted">New here? Signing in creates your account.</p>
      {step === 'email' ? (
        <form onSubmit={sendCode} className="stack">
          <label>
            Email
            <input type="email" required autoFocus autoComplete="email" value={email}
              onChange={(e) => setEmail(e.target.value)} />
          </label>
          <button disabled={busy}>{busy ? 'Sending…' : 'Email me a code'}</button>
        </form>
      ) : (
        <form onSubmit={verify} className="stack">
          <p>We sent a 6-digit code to <strong>{email}</strong>. It expires in 10 minutes.</p>
          <label>
            Code
            <input inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{6}" maxLength={6} required autoFocus
              value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))} />
          </label>
          <button disabled={busy || code.length !== 6}>{busy ? 'Checking…' : 'Sign in'}</button>
          <div className="row">
            <button type="button" className="link" disabled={busy} onClick={() => sendCode()}>Resend code</button>
            <button type="button" className="link" onClick={() => { setStep('email'); setCode('') }}>Use another email</button>
          </div>
        </form>
      )}
      {error && <p className="error" role="alert">{error}</p>}
    </section>
  )
}
