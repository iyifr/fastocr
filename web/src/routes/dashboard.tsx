import { useState, type FormEvent } from 'react'
import { createFileRoute, redirect, useRouter } from '@tanstack/react-router'
import { ApiError, api, type ApiKey, type User } from '../api'
import { RequestLogTable } from '../components/RequestLog'

export const Route = createFileRoute('/dashboard')({
  loader: async () => {
    try {
      const [{ user }, { keys }] = await Promise.all([
        api<{ user: User }>('/v1/me'),
        api<{ keys: ApiKey[] }>('/v1/keys'),
      ])
      return { user, keys }
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) throw redirect({ to: '/login' })
      throw e
    }
  },
  component: Dashboard,
  errorComponent: ({ error }) => <section className="narrow"><p className="error">{error instanceof Error ? error.message : String(error)}</p></section>,
})

const when = (ts: number | null) => (ts ? new Date(ts * 1000).toLocaleString() : 'Never')

function Dashboard() {
  const { user, keys } = Route.useLoaderData()
  const router = useRouter()
  const [name, setName] = useState('')
  const [secret, setSecret] = useState('')
  const [error, setError] = useState('')
  const [copied, setCopied] = useState(false)

  async function create(e: FormEvent) {
    e.preventDefault()
    setError('')
    try {
      const res = await api<{ secret: string }>('/v1/keys', { method: 'POST', body: { name } })
      setSecret(res.secret)
      setCopied(false)
      setName('')
      await router.invalidate()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Network error')
    }
  }

  async function revoke(k: ApiKey) {
    if (!confirm(`Revoke "${k.name}"? Requests using it will fail immediately.`)) return
    await api(`/v1/keys/${k.id}`, { method: 'DELETE' })
    await router.invalidate()
  }

  async function logout() {
    await api('/v1/auth/logout', { method: 'POST' })
    await router.navigate({ to: '/' })
  }

  return (
    <section>
      <div className="row spread">
        <h1>API keys</h1>
        <div className="row">
          <span className="muted">{user.email}</span>
          <button className="secondary" onClick={logout}>Sign out</button>
        </div>
      </div>

      {secret && (
        <div className="callout">
          <p><strong>Copy your key now.</strong> You won't be able to see it again.</p>
          <div className="row">
            <code className="secret">{secret}</code>
            <button onClick={() => navigator.clipboard.writeText(secret).then(() => setCopied(true))}>
              {copied ? 'Copied' : 'Copy'}
            </button>
          </div>
        </div>
      )}

      <form onSubmit={create} className="row">
        <input placeholder="Key name, e.g. production" required maxLength={64} value={name}
          onChange={(e) => setName(e.target.value)} />
        <button>Create key</button>
      </form>
      {error && <p className="error" role="alert">{error}</p>}

      {keys.length === 0 ? (
        <p className="muted">No keys yet. Create one to start calling the API.</p>
      ) : (
        <table>
          <thead>
            <tr><th>Name</th><th>Key</th><th>Requests</th><th>Last used</th><th>Created</th><th /></tr>
          </thead>
          <tbody>
            {keys.map((k) => (
              <tr key={k.id}>
                <td>{k.name}</td>
                <td><code>{k.preview}</code></td>
                <td>{k.request_count.toLocaleString()}</td>
                <td>{when(k.last_used_at)}</td>
                <td>{when(k.created_at)}</td>
                <td><button className="link danger" onClick={() => revoke(k)}>Revoke</button></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <RequestLogTable keys={keys} onActivity={() => router.invalidate()} />
    </section>
  )
}
