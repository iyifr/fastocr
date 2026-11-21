import { Link, createFileRoute } from '@tanstack/react-router'
import { useState } from 'react'
import { API_URL } from '../api'
import { Playground } from '../components/Playground'

export const Route = createFileRoute('/docs')({ component: Docs })

function Code({ children }: { children: string }) {
  return <pre className="code">{children}</pre>
}

function Tabs({ items }: { items: { label: string; code: string }[] }) {
  const [i, setI] = useState(0)
  return (
    <div className="codetabs">
      <div className="tabs" role="tablist">
        {items.map((it, n) => (
          <button key={it.label} role="tab" aria-selected={i === n} className={i === n ? 'tab active' : 'tab'} onClick={() => setI(n)}>
            {it.label}
          </button>
        ))}
      </div>
      <pre className="code">{items[i].code}</pre>
    </div>
  )
}

const TOC = [
  ['overview', 'Overview'],
  ['try', 'Try it out'],
  ['quickstart', 'Quickstart'],
  ['auth', 'Authentication'],
  ['images', 'Images'],
  ['documents', 'PDFs and slides'],
  ['responses', 'Responses'],
  ['examples', 'Code examples'],
  ['errors', 'Errors'],
  ['limits', 'Limits'],
  ['accuracy', 'Getting good results'],
  ['keys', 'Managing keys'],
  ['reference', 'API reference'],
] as const

function Docs() {
  return (
    <div className="docs-layout">
      <aside className="toc">
        <nav>
          {TOC.map(([id, label]) => (
            <a key={id} href={`#${id}`}>
              {label}
            </a>
          ))}
        </nav>
      </aside>

      <article className="docs">
        <h1>Docs</h1>
        <p className="lead">
          fastocr turns images, PDFs and slide decks into text with one HTTP request. Send a file and get back the text
          lines in reading order.
        </p>

        <h2 id="overview">Overview</h2>
        <ul>
          <li>
            <strong>Base URL:</strong> <code>{API_URL}</code>
          </li>
          <li>
            <strong>Auth:</strong> an API key in the <code>Authorization: Bearer</code> header.
          </li>
          <li>
            <strong>Inputs:</strong> JPEG and PNG images, PDF and PPTX documents.
          </li>
          <li>
            <strong>Output:</strong> JSON with text lines in reading order, and per page for documents.
          </li>
        </ul>

        <h2 id="try">Try it out</h2>
        <p>
          Run a real request against the live API. Use your own file or one of the samples. Calls count against your
          key's usage and rate limit like any other request.
        </p>
        <Playground />

        <h2 id="quickstart">Quickstart</h2>
        <ol>
          <li>
            <Link to="/login">Sign in</Link> with your email. We send you a 6-digit code, and your account is created the
            first time you sign in.
          </li>
          <li>
            Create a key on the <Link to="/dashboard">dashboard</Link>. It's shown once, so store it somewhere safe.
          </li>
          <li>Send a file:</li>
        </ol>
        <Code>{`export FASTOCR_KEY=focr_live_...

curl ${API_URL}/ocr/general/upload \\
  -H "Authorization: Bearer $FASTOCR_KEY" \\
  -F file=@receipt.png`}</Code>
        <Code>{`{
  "lines": ["CORNER BAKERY", "12 Admiralty Way, Lekki", "Receipt #2041 21 Nov 2026",
            "Sourdough loaf", "x1", "3,500.00", "...", "TOTAL", "NGN 12,500.00"],
  "content_ok": true
}`}</Code>

        <h2 id="auth">Authentication</h2>
        <p>
          Every OCR request needs a key in the <code>Authorization</code> header:
        </p>
        <Code>{`Authorization: Bearer focr_live_<id>_<secret>`}</Code>
        <p>
          Keys are tied to your account. fastocr stores only a hash of the secret, so a lost key can't be recovered:
          revoke it and create a new one. A revoked key stops working right away. Keep keys on your server and don't ship
          them in browser or mobile apps.
        </p>

        <h2 id="images">Images</h2>
        <p>JPEG or PNG. Upload the file as multipart form data, or send it base64-encoded in JSON.</p>
        <table>
          <thead>
            <tr>
              <th>Endpoint</th>
              <th>Body</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>
                <code>POST /ocr/general/upload</code>
              </td>
              <td>
                multipart, field <code>file</code>
              </td>
            </tr>
            <tr>
              <td>
                <code>POST /ocr/general</code>
              </td>
              <td>
                JSON <code>{'{ "image": "<base64>" }'}</code>
              </td>
            </tr>
          </tbody>
        </table>
        <Code>{`# multipart
curl ${API_URL}/ocr/general/upload -H "Authorization: Bearer $FASTOCR_KEY" -F file=@photo.jpg

# JSON (base64, without a data: prefix)
curl ${API_URL}/ocr/general -H "Authorization: Bearer $FASTOCR_KEY" \\
  -H "Content-Type: application/json" \\
  -d "{\\"image\\": \\"$(base64 < photo.jpg | tr -d '\\n')\\"}"`}</Code>
        <p>Use multipart when you can. It's smaller on the wire, because base64 adds about a third to the size.</p>

        <h2 id="documents">PDFs and slides</h2>
        <p>
          <code>POST /document/ocr</code> takes a PDF or PPTX of up to 50 MB in the multipart field <code>file</code>.
          Each page or slide is rendered at 150 DPI, and the pages are read in parallel.
        </p>
        <Code>{`curl ${API_URL}/document/ocr -H "Authorization: Bearer $FASTOCR_KEY" -F file=@report.pdf`}</Code>
        <Code>{`{
  "pages": [
    { "page": 1, "lines": ["Quarterly Report", "Q3 2026", "Revenue grew 18% year on year."] },
    { "page": 2, "lines": ["Next Steps", "1. Hire three bakers"] }
  ],
  "content_ok": true
}`}</Code>
        <p>
          Scanned PDFs work the same as digital ones, because every page is treated as an image. For long documents,
          split the file into several requests so each finishes within the 60-second limit.
        </p>

        <h2 id="responses">Responses</h2>
        <table>
          <thead>
            <tr>
              <th>Field</th>
              <th>Type</th>
              <th>Meaning</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>
                <code>lines</code>
              </td>
              <td>string[]</td>
              <td>Text lines in reading order: top to bottom, then left to right. Words separated by a wide gap, such as table columns, come back as separate lines. Images only.</td>
            </tr>
            <tr>
              <td>
                <code>pages</code>
              </td>
              <td>{'{ page, lines }[]'}</td>
              <td>One entry per page or slide, numbered from 1. Documents only.</td>
            </tr>
            <tr>
              <td>
                <code>content_ok</code>
              </td>
              <td>boolean</td>
              <td>
                True when any text was found. A blank image returns 200 with <code>content_ok: false</code>.
              </td>
            </tr>
            <tr>
              <td>
                <code>error</code>
              </td>
              <td>string</td>
              <td>Present only when something went wrong while reading the file.</td>
            </tr>
          </tbody>
        </table>
        <p>Every OCR response also carries these headers. Browsers can read them too, because the OCR routes allow cross-origin calls with a Bearer key.</p>
        <ul>
          <li>
            <code>X-Request-Id</code>: the ID shown for this call in your dashboard's request log.
          </li>
          <li>
            <code>X-Cache</code>: <code>HIT</code> when you have sent the exact same image before. The result comes from a cache that stays private to your account and lasts up to 24 hours, so no OCR runs. <code>MISS</code> when it was read fresh. Image endpoints only.
          </li>
          <li>
            <code>Server-Timing</code>: the time spent on OCR, for example <code>ocr;dur=412.3</code>. Anything above that in your round trip is upload and network time.
          </li>
        </ul>

        <h2 id="examples">Code examples</h2>
        <Tabs
          items={[
            {
              label: 'JavaScript',
              code: `import { readFile } from 'node:fs/promises'

const form = new FormData()
form.append('file', new Blob([await readFile('receipt.png')]), 'receipt.png')

const res = await fetch('${API_URL}/ocr/general/upload', {
  method: 'POST',
  headers: { Authorization: \`Bearer \${process.env.FASTOCR_KEY}\` },
  body: form,
})
if (!res.ok) throw new Error(\`fastocr \${res.status}: \${await res.text()}\`)
const { lines } = await res.json()
console.log(lines.join('\\n'))`,
            },
            {
              label: 'Python',
              code: `import os, requests

with open("receipt.png", "rb") as f:
    res = requests.post(
        "${API_URL}/ocr/general/upload",
        headers={"Authorization": f"Bearer {os.environ['FASTOCR_KEY']}"},
        files={"file": f},
        timeout=30,
    )
res.raise_for_status()
print("\\n".join(res.json()["lines"]))`,
            },
            {
              label: 'Go',
              code: `body := &bytes.Buffer{}
w := multipart.NewWriter(body)
part, _ := w.CreateFormFile("file", "receipt.png")
f, _ := os.Open("receipt.png")
io.Copy(part, f)
w.Close()

req, _ := http.NewRequest("POST", "${API_URL}/ocr/general/upload", body)
req.Header.Set("Authorization", "Bearer "+os.Getenv("FASTOCR_KEY"))
req.Header.Set("Content-Type", w.FormDataContentType())
res, err := http.DefaultClient.Do(req)`,
            },
            {
              label: 'Retry on 429',
              code: `async function ocr(form: FormData, tries = 3): Promise<Response> {
  const res = await fetch('${API_URL}/ocr/general/upload', {
    method: 'POST',
    headers: { Authorization: \`Bearer \${process.env.FASTOCR_KEY}\` },
    body: form,
  })
  if (res.status === 429 && tries > 1) {
    const wait = Number(res.headers.get('Retry-After') ?? 1)
    await new Promise((r) => setTimeout(r, wait * 1000))
    return ocr(form, tries - 1)
  }
  return res
}`,
            },
          ]}
        />

        <h2 id="errors">Errors</h2>
        <p>
          Authentication and rate-limit errors come back as <code>{'{ "error": "<code>", "message": "..." }'}</code>.
          Problems with the file come back as <code>{'{ "detail": "..." }'}</code>.
        </p>
        <table>
          <thead>
            <tr>
              <th>Status</th>
              <th>Error</th>
              <th>Meaning</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>400</td>
              <td>
                <code>detail</code>
              </td>
              <td>
                No file in the <code>file</code> field, an empty or unreadable file, invalid base64, or an unsupported
                document type.
              </td>
            </tr>
            <tr>
              <td>401</td>
              <td>
                <code>missing_api_key</code>
              </td>
              <td>
                No <code>Authorization: Bearer</code> header, or it isn't in the fastocr key format.
              </td>
            </tr>
            <tr>
              <td>401</td>
              <td>
                <code>invalid_api_key</code>
              </td>
              <td>The key is wrong or was revoked.</td>
            </tr>
            <tr>
              <td>413</td>
              <td></td>
              <td>Body over 50 MB.</td>
            </tr>
            <tr>
              <td>422</td>
              <td>
                <code>detail</code>
              </td>
              <td>The JSON body couldn't be parsed.</td>
            </tr>
            <tr>
              <td>429</td>
              <td>
                <code>rate_limited</code>
              </td>
              <td>
                Too many requests for this key. Wait for the number of seconds in <code>Retry-After</code>.
              </td>
            </tr>
            <tr>
              <td>504</td>
              <td>
                <code>detail</code>
              </td>
              <td>Processing took longer than the time limit. Send a smaller image or split the document.</td>
            </tr>
          </tbody>
        </table>

        <h2 id="limits">Limits</h2>
        <table>
          <tbody>
            <tr>
              <td>Request rate</td>
              <td>10 requests/second per key, with bursts of up to 20</td>
            </tr>
            <tr>
              <td>Upload size</td>
              <td>50 MB</td>
            </tr>
            <tr>
              <td>Image time limit</td>
              <td>10 seconds</td>
            </tr>
            <tr>
              <td>Document time limit</td>
              <td>60 seconds</td>
            </tr>
            <tr>
              <td>Active keys</td>
              <td>10 per account</td>
            </tr>
          </tbody>
        </table>

        <h2 id="accuracy">Getting good results</h2>
        <ul>
          <li>Text should be at least about 20 pixels tall. Upscaling a blurry photo won't add detail.</li>
          <li>Shoot straight on, with even light and no glare. Strong shadows and reflections cause missed words.</li>
          <li>Crop to the area you need. Smaller images are faster and pick up less background noise.</li>
          <li>The model reads printed Latin-script text best, such as English. Handwriting is unreliable.</li>
          <li>
            <code>lines</code> is plain text. Pull out fields such as totals or dates with your own rules on top.
          </li>
        </ul>

        <h2 id="keys">Managing keys</h2>
        <p>
          The <Link to="/dashboard">dashboard</Link> lists your keys with their request counts and when each was last
          used. Create a separate key for each app or environment, so you can revoke one without affecting the others.
          Request counts update within a few seconds.
        </p>

        <h2 id="reference">API reference</h2>
        <p>
          Every endpoint and schema is in the <a href="/api/docs">interactive API reference</a>. The OpenAPI spec is at{' '}
          <a href="/api/openapi.json">/openapi.json</a>.
        </p>
      </article>
    </div>
  )
}
