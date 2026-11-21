import { Link, createFileRoute } from '@tanstack/react-router'
import { API_URL } from '../api'

export const Route = createFileRoute('/docs')({ component: Docs })

function Code({ children }: { children: string }) {
  return <pre className="code">{children}</pre>
}

function Docs() {
  return (
    <article className="docs">
      <h1>Docs</h1>

      <h2 id="quickstart">Quickstart</h2>
      <ol>
        <li><Link to="/login">Sign in</Link> with your email. Your account is created on first sign-in.</li>
        <li>Create a key on the <Link to="/dashboard">dashboard</Link>. It's shown once, so store it somewhere safe.</li>
        <li>Send it in the <code>Authorization</code> header on every request.</li>
      </ol>
      <Code>{`export FASTOCR_KEY=focr_live_...

curl ${API_URL}/ocr/general/upload \\
  -H "Authorization: Bearer $FASTOCR_KEY" \\
  -F file=@photo.jpg`}</Code>
      <Code>{`{ "lines": ["INVOICE #2041", "Total  ₦12,500.00"], "content_ok": true }`}</Code>

      <h2 id="images">Images</h2>
      <p>JPEG or PNG. Upload a file with multipart, or send base64 in JSON.</p>
      <Code>{`# multipart
curl ${API_URL}/ocr/general/upload -H "Authorization: Bearer $FASTOCR_KEY" -F file=@photo.jpg

# JSON
curl ${API_URL}/ocr/general -H "Authorization: Bearer $FASTOCR_KEY" \\
  -H "Content-Type: application/json" \\
  -d "{\\"image\\": \\"$(base64 < photo.jpg)\\"}"`}</Code>
      <p>Response: <code>lines</code> (text lines in reading order) and <code>content_ok</code> (true when any text was found).</p>

      <h2 id="documents">PDFs and slide decks</h2>
      <p>PDF or PPTX, up to 50 MB. Each page is rasterised and recognised in parallel.</p>
      <Code>{`curl ${API_URL}/document/ocr -H "Authorization: Bearer $FASTOCR_KEY" -F file=@report.pdf`}</Code>
      <Code>{`{ "pages": [{ "page": 1, "lines": ["Annual Report", "..."] }], "content_ok": true }`}</Code>

      <h2 id="errors">Errors and limits</h2>
      <table>
        <thead><tr><th>Status</th><th>Error</th><th>Meaning</th></tr></thead>
        <tbody>
          <tr><td>401</td><td><code>missing_api_key</code></td><td>No <code>Authorization: Bearer</code> header.</td></tr>
          <tr><td>401</td><td><code>invalid_api_key</code></td><td>Key is wrong or was revoked.</td></tr>
          <tr><td>429</td><td><code>rate_limited</code></td><td>Over 10 requests/second (burst 20) for this key. Wait for <code>Retry-After</code> seconds.</td></tr>
          <tr><td>413</td><td></td><td>Body over 50 MB.</td></tr>
        </tbody>
      </table>
      <p>Images time out after 10 s, documents after 60 s.</p>

      <h2 id="reference">Full reference</h2>
      <p>Every endpoint and schema is in the <a href="/api/docs">interactive API reference</a> (OpenAPI at <a href="/api/openapi.json">/openapi.json</a>).</p>
    </article>
  )
}
