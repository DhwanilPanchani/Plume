import type { ApiError } from '../lib/api'

/** renders `code` spans in short copy strings */
const inline = (t: string) => t.split('`').map((part, i) => (i % 2 ? <code key={i}>{part}</code> : part))

export function LoadingState({ label = 'Loading forecasts…' }: { label?: string }) {
  return (
    <div className="state" role="status" aria-live="polite">
      <div className="skeleton-stack" aria-hidden="true">
        <div className="skeleton sk-title" />
        <div className="skeleton sk-line" />
        <div className="skeleton sk-line short" />
        <div className="skeleton sk-block" />
      </div>
      <p className="sr-only">{label}</p>
    </div>
  )
}

export function ErrorState({ error, onRetry }: { error: ApiError; onRetry: () => void }) {
  const copy =
    error.kind === 'unreachable'
      ? { title: 'Can’t reach the Plume API', body: 'The dashboard couldn’t connect. Start it with `bin/api serve` (and check PLUME_API_URL in frontend/.env.local), then retry.' }
      : error.kind === 'unauthorized'
        ? { title: 'The API key was rejected', body: `Set PLUME_API_KEY in frontend/.env.local to an active key (bin/api keys create --tenant NAME --name dashboard) and restart the dev server. API said: “${error.message}”` }
        : { title: 'The API returned an error', body: error.message }
  return (
    <div className="state state-error" role="alert">
      <svg viewBox="0 0 24 24" width="34" height="34" aria-hidden="true"><path d="M12 3 2 20h20L12 3z" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinejoin="round" /><path d="M12 10v5M12 17.5v.5" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" /></svg>
      <h2>{copy.title}</h2>
      <p>{inline(copy.body)}</p>
      <button className="btn" onClick={onRetry}>Retry</button>
    </div>
  )
}

export function NoSitesState() {
  return (
    <div className="state" role="status">
      <svg viewBox="0 0 48 48" width="52" height="52" aria-hidden="true"><circle cx="24" cy="24" r="6" fill="none" stroke="currentColor" strokeWidth="2" /><circle cx="24" cy="24" r="15" fill="none" stroke="currentColor" strokeWidth="1.5" strokeDasharray="3 5" /></svg>
      <h2>No sites yet for this tenant</h2>
      <p>Add a monitoring site through the API, ingest its data, then run a forecast:</p>
      <pre>{`curl -H "Authorization: Bearer $KEY" \\
  -X POST localhost:8090/v1/sites \\
  -d '{"name":"Yreka","lat":41.727,"lon":-122.634,
       "source":"airnow","external_id":"060930005"}'
bin/ingest backfill --site <id> ...
bin/forecast run`}</pre>
    </div>
  )
}
