import { Link, createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/')({ component: Home })

function Home() {
  return (
    <section className="hero">
      <h1>OCR that answers in milliseconds.</h1>
      <p className="lead">
        Send an image, PDF or slide deck and get text lines back. One HTTP call, an API key, nothing to install.
      </p>
      <div className="row">
        <Link to="/login" className="button">Get an API key</Link>
        <Link to="/docs" className="button secondary">Read the docs</Link>
      </div>
      <pre className="code">{`curl https://fastocr.fly.dev/ocr/general/upload \\
  -H "Authorization: Bearer $FASTOCR_KEY" \\
  -F file=@receipt.jpg`}</pre>
    </section>
  )
}
