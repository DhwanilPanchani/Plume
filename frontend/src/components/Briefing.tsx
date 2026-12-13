import { useEffect, useRef, useState } from 'react'
import { ApiError, getAlerts, leadOf, type AlertRow, type Site, type SiteForecast } from '../lib/api'
import { getBriefingUsage, postBriefing, validateLayout, type BriefingUsage, type Layout } from '../lib/briefing'
import { BAND_LABEL, css, markerStyle, pct } from '../lib/color'
import { fmtUtc } from '../lib/format'
import { useObservations } from '../lib/useObservations'
import { FanChart } from './FanChart'
import { SiteList } from './SiteList'

const EXAMPLES = ['Brief me on tomorrow’s sites', 'Which sites are worst in the next 6 hours?', 'Show me the sites with alerts']

export type BriefingUi =
  | { kind: 'idle' }
  | { kind: 'loading' }
  | { kind: 'unavailable'; why: 'disabled' | 'not_configured' | 'budget_exhausted'; cap?: string; detail?: string }
  | { kind: 'fallback'; why: 'upstream_error' | 'invalid_output' | 'request_failed'; detail?: string }

interface BoxProps {
  siteIds: ReadonlySet<number>
  /** called with a layout that passed BOTH the server's and the browser's validation */
  onLayout: (layout: Layout, request: string, recorded?: boolean) => void
}

/** The briefing input and every state around it. It never renders model output: it only hands a validated layout to the app. */
export function BriefingBox({ siteIds, onLayout }: BoxProps) {
  const [text, setText] = useState('')
  const [ui, setUi] = useState<BriefingUi>({ kind: 'idle' })
  const [usage, setUsage] = useState<BriefingUsage | null>(null)
  const ac = useRef<AbortController | null>(null)

  const refreshUsage = () => getBriefingUsage().then(setUsage).catch(() => setUsage(null))
  useEffect(() => {
    void refreshUsage()
    return () => ac.current?.abort()
  }, [])

  // The server's own pre-flight (kill switch / not configured / cap reached) wins over local state: the box is disabled, not just warned.
  const blocked: BriefingUi | null =
    usage && !usage.enabled ? { kind: 'unavailable', why: 'disabled' }
    : usage && !usage.configured ? { kind: 'unavailable', why: 'not_configured' }
    : usage && usage.exhausted ? { kind: 'unavailable', why: 'budget_exhausted', cap: usage.used_today >= usage.max_per_day ? 'daily' : 'total' }
    : null
  const shown = blocked ?? ui

  async function submit(request: string) {
    const q = request.trim()
    if (!q || ui.kind === 'loading' || blocked) return
    setText(q)
    ac.current?.abort()
    const ctl = (ac.current = new AbortController())
    setUi({ kind: 'loading' })
    try {
      const res = await postBriefing(q, ctl.signal)
      void refreshUsage()
      if (res.status === 'ok') {
        const layout = validateLayout(res.layout, siteIds)
        if (!layout) {
          console.warn('[briefing] layout rejected by the browser-side validator; showing the default dashboard')
          setUi({ kind: 'fallback', why: 'invalid_output' })
          return
        }
        setUi({ kind: 'idle' })
        onLayout(layout, q, res.recorded === true)
      } else if (res.status === 'disabled' || res.status === 'not_configured' || res.status === 'budget_exhausted') {
        setUi({ kind: 'unavailable', why: res.status, cap: res.cap, detail: res.reason })
      } else {
        setUi({ kind: 'fallback', why: res.status, detail: res.reason })
      }
    } catch (e) {
      if ((e as Error).name === 'AbortError') return setUi({ kind: 'idle' })
      setUi({ kind: 'fallback', why: 'request_failed', detail: e instanceof ApiError ? e.message : 'The request failed.' })
    }
  }

  const disabled = shown.kind === 'unavailable'
  return (
    <section className="briefing" aria-label="AI briefing">
      <form
        onSubmit={(e) => {
          e.preventDefault()
          void submit(text)
        }}
      >
        <label htmlFor="briefing-input" className="briefing-label">
          Ask for a briefing <span className="ai-tag" title="The AI only arranges existing components. It never produces numbers.">AI layout</span>
        </label>
        <div className="briefing-row">
          <input
            id="briefing-input"
            type="text"
            value={text}
            maxLength={400}
            disabled={disabled}
            placeholder={disabled ? 'Briefing unavailable' : 'e.g. brief me on tomorrow’s sites'}
            onChange={(e) => setText(e.target.value)}
            autoComplete="off"
          />
          {shown.kind === 'loading' ? (
            <button type="button" className="bbtn ghost" onClick={() => (ac.current?.abort(), setUi({ kind: 'idle' }))}>Cancel</button>
          ) : (
            <button type="submit" className="bbtn" disabled={disabled || !text.trim()}>Brief me</button>
          )}
        </div>
      </form>

      {shown.kind === 'idle' && !disabled && (
        <div className="chips" aria-label="Example requests">
          {EXAMPLES.map((x) => (
            <button key={x} type="button" className="chip" onClick={() => void submit(x)}>{x}</button>
          ))}
        </div>
      )}
      {shown.kind === 'idle' && usage && usage.configured && usage.enabled && !usage.exhausted && (
        <p className="muted small" data-testid="briefing-usage">
          {usage.recorded
            ? 'Pre-recorded example: this public demo replays one saved AI briefing for any request and never calls a model.'
            : <>{usage.demo ? 'Demo mode: a local stand-in, no cloud call. ' : ''}{usage.max_per_day - usage.used_today} of {usage.max_per_day} briefings left today (resets 00:00 UTC)</>}
        </p>
      )}

      <div aria-live="polite">
        {shown.kind === 'loading' && (
          <div className="briefing-state loading" role="status">
            <span className="dots" aria-hidden="true"><i /><i /><i /></span>
            <div>
              <b>Composing your briefing…</b>
              <p className="muted small">The AI endpoint scales to zero when idle, so the first request after a pause can take up to a minute. You can keep using the map.</p>
            </div>
          </div>
        )}
        {shown.kind === 'unavailable' && <Unavailable s={shown} usage={usage} />}
        {shown.kind === 'fallback' && (
          <div className="briefing-state warn" role="alert">
            <b>{shown.why === 'invalid_output' ? 'The AI’s layout didn’t pass validation' : shown.why === 'upstream_error' ? 'The AI endpoint didn’t answer' : 'Couldn’t reach the briefing service'}</b>
            <p className="muted small">Showing the default dashboard instead. Nothing from the AI was displayed.{shown.why === 'request_failed' && shown.detail ? ` (${shown.detail})` : ''}</p>
            <button type="button" className="link" onClick={() => void submit(text)}>Try again</button>
          </div>
        )}
      </div>
    </section>
  )
}

function Unavailable({ s, usage }: { s: Extract<BriefingUi, { kind: 'unavailable' }>; usage: BriefingUsage | null }) {
  const copy =
    s.why === 'disabled'
      ? { t: 'AI briefings are switched off', b: 'The operator has turned the briefing feature off (kill switch). Everything else works as normal.' }
      : s.why === 'not_configured'
        ? { t: 'AI briefings aren’t set up', b: 'No RunPod endpoint is configured on this server, so there is nothing to call. The dashboard is unaffected.' }
        : s.cap === 'daily'
          ? { t: 'Daily briefing limit reached', b: `All ${usage?.max_per_day ?? ''} briefings for today are used. The limit resets at 00:00 UTC. This cap keeps the paid AI endpoint within budget.` }
          : { t: 'Briefing allowance used up', b: 'The total allowance for AI briefings has been spent. An operator can raise it in the server configuration.' }
  return (
    <div className="briefing-state off" role="status" data-testid={`briefing-${s.why}`}>
      <b>{copy.t}</b>
      <p className="muted small">{copy.b}</p>
    </div>
  )
}

/* ---------------------------------------------------------------- the composed screen */

interface ViewProps {
  layout: Layout
  request: string
  /** the fixed pre-recorded briefing (public demo), not a live model answer */
  recorded?: boolean
  sites: Site[]
  forecasts: Map<number, SiteForecast>
  selectedId: number | null
  onSelect: (id: number) => void
  onFocus: (siteId: number, lead?: number) => void
  onClose: () => void
  reduced: boolean
}

/**
 * Renders a validated layout with REAL components. Each component receives IDs and fetches/reads its own live data;
 * the layout never carries a value. Anything referencing an ID that is gone shows an explicit "not found" card.
 */
export function BriefingView({ layout, request, recorded, sites, forecasts, selectedId, onSelect, onFocus, onClose, reduced }: ViewProps) {
  const byId = new Map(sites.map((s) => [s.id, s]))
  const [alerts, setAlerts] = useState<{ status: 'loading' | 'ready' | 'error'; rows: AlertRow[] }>({ status: 'loading', rows: [] })
  const needsAlerts = layout.components.some((c) => c.type === 'alert-summary')
  useEffect(() => {
    if (!needsAlerts) return
    const ac = new AbortController()
    getAlerts(ac.signal)
      .then((rows) => setAlerts({ status: 'ready', rows }))
      .catch((e) => e.name !== 'AbortError' && setAlerts({ status: 'error', rows: [] }))
    return () => ac.abort()
  }, [needsAlerts])

  return (
    <section className="briefing-view" aria-label="Briefing">
      <header className="briefing-head">
        <div>
          <h2>Briefing</h2>
          <p className="muted small">“{request}”</p>
        </div>
        <button className="bbtn ghost" onClick={onClose}>Default dashboard</button>
      </header>
      <p className="provenance small">
        {recorded
          ? 'Pre-recorded example: an arrangement an AI model produced earlier for “Which sites are worst in the next 6 hours?”, replayed unchanged. Every number below is live forecast data, read by ID, not written by the AI.'
          : 'Arranged by AI from your request. Every number below is live forecast data, read by ID, not written by the AI.'}
      </p>
      <ol className="cards">
        {layout.components.map((c, i) => (
          <li key={i} className="card" style={{ animationDelay: reduced ? '0s' : `${i * 70}ms` }}>
            {c.type === 'ranked-site-list' && (
              <>
                <h3>Sites ranked by risk <span className="lead-tag">at +{c.lead_h} h</span></h3>
                <SiteList
                  sites={c.site_ids ? sites.filter((s) => c.site_ids!.includes(s.id)) : sites}
                  forecasts={forecasts}
                  lead={c.lead_h}
                  selectedId={selectedId}
                  onSelect={(id) => onFocus(id, c.lead_h)}
                  reduced={reduced}
                />
              </>
            )}
            {c.type === 'map-focus' && (
              <MapFocusCard site={byId.get(c.site_id)} forecast={forecasts.get(c.site_id)} lead={c.lead_h} onFocus={onFocus} />
            )}
            {c.type === 'fan-chart' && <FanCard site={byId.get(c.site_id)} forecast={forecasts.get(c.site_id)} reduced={reduced} onSelect={onSelect} />}
            {c.type === 'alert-summary' && <AlertCard alert={alerts.rows.find((a) => a.id === c.alert_id)} state={alerts.status} site={(id) => byId.get(id)} onSelect={onSelect} />}
          </li>
        ))}
      </ol>
    </section>
  )
}

function bandOf(f: SiteForecast | undefined, lead: number) {
  const e = leadOf(f, lead)?.exceedance
  return e ? markerStyle(e['35.5'], e['55.5']) : null
}

function MapFocusCard({ site, forecast, lead, onFocus }: { site?: Site; forecast?: SiteForecast; lead?: number; onFocus: (id: number, lead?: number) => void }) {
  if (!site) return <NotFound what="site" />
  const st = lead ? bandOf(forecast, lead) : null
  return (
    <>
      <h3>Map focus</h3>
      <p>
        <b>{site.name}</b>
        {lead && <span className="lead-tag">at +{lead} h</span>}
        {st && <span className={`band band-${st.band}`} style={{ borderColor: css(st.color) }}>{BAND_LABEL[st.band]} risk</span>}
      </p>
      <button className="bbtn ghost" onClick={() => onFocus(site.id, lead)}>Show on map</button>
    </>
  )
}

function FanCard({ site, forecast, reduced, onSelect }: { site?: Site; forecast?: SiteForecast; reduced: boolean; onSelect: (id: number) => void }) {
  const { obs, reload } = useObservations(site?.id ?? 0, forecast?.issue_time)
  if (!site) return <NotFound what="site" />
  if (!forecast) {
    return (
      <>
        <h3>{site.name}</h3>
        <p className="muted small">No forecast for this site yet.</p>
      </>
    )
  }
  const last = forecast.last_observed_pm25 ?? null
  return (
    <>
      <h3>
        <button className="link strong" onClick={() => onSelect(site.id)} title="Open full details">{site.name}</button> <span className="muted small">forecast fan · µg/m³</span>
      </h3>
      {obs.status === 'error' && (
        <p className="inline-error" role="alert">Recent observations unavailable ({obs.err}) <button className="link" onClick={() => reload()}>retry</button></p>
      )}
      <FanChart forecasts={forecast.forecasts} obs={obs.data} issueTime={forecast.issue_time} lastObs={last} activeLead={-1} siteName={site.name} reduced={reduced} />
    </>
  )
}

function AlertCard({ alert, state, site, onSelect }: { alert?: AlertRow; state: 'loading' | 'ready' | 'error'; site: (id: number) => Site | undefined; onSelect: (id: number) => void }) {
  if (state === 'loading') return <div className="skeleton sk-block" role="status" aria-label="Loading alert" />
  if (state === 'error') return <p className="inline-error" role="alert">Couldn’t load alerts.</p>
  if (!alert) return <NotFound what="alert" />
  const s = site(alert.site_id)
  return (
    <>
      <h3>Alert <span className={`status-chip st-${alert.delivery_status}`}>{alert.delivery_status.replace('_', ' ')}</span></h3>
      <p>
        {s ? <button className="link strong" onClick={() => onSelect(s.id)}>{s.name}</button> : `Site ${alert.site_id}`}: chance of PM2.5 &gt; <b>{alert.threshold}</b> µg/m³ at <span className="lead-tag">+{alert.lead_h} h</span> was <b>{pct(alert.probability)}</b> (rule fires at {pct(alert.min_probability)}).
      </p>
      <p className="muted small">Forecast issued {fmtUtc(alert.issue_time)} · fired {fmtUtc(alert.fired_at)}</p>
    </>
  )
}

const NotFound = ({ what }: { what: string }) => (
  <p className="muted small" role="status">That {what} is no longer available.</p>
)
