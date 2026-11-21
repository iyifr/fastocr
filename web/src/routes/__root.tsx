import { Link, Outlet, createRootRoute } from '@tanstack/react-router'

export const Route = createRootRoute({
  component: () => (
    <>
      <header className="nav">
        <Link to="/" className="brand">fastocr</Link>
        <nav>
          <Link to="/docs" activeProps={{ className: 'active' }}>Docs</Link>
          <Link to="/dashboard" activeProps={{ className: 'active' }}>Dashboard</Link>
        </nav>
      </header>
      <main>
        <Outlet />
      </main>
    </>
  ),
  notFoundComponent: () => (
    <section className="narrow">
      <h1>Not found</h1>
      <Link to="/">Go home</Link>
    </section>
  ),
})
