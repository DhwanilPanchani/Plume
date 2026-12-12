import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, getObservations, leadOf } from '../lib/api'
import type { ObsPoint, Site, SiteForecast } from '../lib/api'
import { aqiCategory, THRESHOLD_LABEL } from '../lib/aqi'
import { BAND_LABEL, css, markerStyle, pct } from '../lib/color'
import { ageText, fmtUtc, ug } from '../lib/format'
import { FanChart } from './FanChart'

interface Props {
  site: Site
  forecast: SiteForecast | undefined
  lead: number
  onClose: () => void
  reduced: boolean
}

function Category({ v }: { v: number }) {
  const c = aqiCategory(v)
  return (
    <span className="cat">
      <i style={{ background: c.color }} aria-hidden="true" />
      {c.label}
    </span>
  )
}

export function DetailPanel({ site, forecast, lead, onClose, reduced }: Props) {
  const [obs, setObs] = useState<{ status: 'loading' | 'ready' | 'error'; data: ObsPoint[]; err?: string }>({ status: 'loading', data: [] })
  const closeRef = useRef<HTMLButtonElement>(null)
  const issue = forecast?.issue_time

  const load = useCallback(() => {
    if (!issue) return () => {}
    const ac = new AbortController()
    setObs((o) => ({ ...o, status: 'loading' }))
    // 24 h before the issue time up to the end of the forecast horizon (anything after the issue is "observed since issue")
    const until = new Date(new Date(issue).getTime() + 12 * 3_600_000).toISOString()
    getObservations(site.id, until, 36, ac.signal)
      .then((data) => setObs({ status: 'ready', data }))
      .catch((e) => e.name !== 'AbortError' && setObs({ status: 'error', data: [], err: e instanceof ApiError ? e.message : 'Could not load observations.' }))
    return () => ac.abort()
  }, [site.id, issue])
  useEffect(() => load(), [load])
  useEffect(() => closeRef.current?.focus({ preventScroll: true }), [site.id])

  const cur = leadOf(forecast, lead)
  const p35 = cur?.exceedance['35.5'] ?? 0
  const p55 = cur?.exceedance['55.5'] ?? 0
  // Numbers are ALWAYS the model's real output for the labeled lead (never tweened). Only the visual meters/colors morph, in CSS.
  const [t35, t55, tMed, tLo, tHi] = [p35, p55, cur?.quantiles['q0.5'] ?? 0, cur?.quantiles['q0.1'] ?? 0, cur?.quantiles['q0.9'] ?? 0]
  const style = markerStyle(cur ? p35 : undefined, cur ? p55 : undefined)

  const issueMs = issue ? new Date(issue).getTime() : 0
  const lastObsPt = [...obs.data].reverse().find((o) => new Date(o.ts).getTime() <= issueMs)
  const lastObs = lastObsPt?.pm25 ?? forecast?.last_observed_pm25 ?? null

  return (
    <aside className="detail" aria-label={`Details for ${site.name}`}>
      <header>
        <div>
          <h2>{site.name}</h2>
          <p className="muted">{site.source.toUpperCase()} {site.external_id} · {site.lat.toFixed(3)}, {site.lon.toFixed(3)}</p>
        </div>
        <button ref={closeRef} className="icon-btn" onClick={onClose} aria-label="Close details">
          <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="m3 3 10 10M13 3 3 13" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" /></svg>
        </button>
      </header>

      {!forecast || !cur ? (
        <div className="state compact" role="status">
          <h3>No forecast for this site{forecast ? ` at +${lead} h` : ' yet'}</h3>
          <p>
            {forecast
              ? 'This lead time is missing from the latest run.'
              : 'A forecast needs recent observations and HRRR-Smoke features for the site. After ingesting them (bin/ingest backfill --site ' + site.id + '), run bin/forecast run.'}
          </p>
        </div>
      ) : (
        <>
          <section className="risk" aria-live="polite" aria-atomic="true">
            <div className="risk-head">
              <span className={`band band-${style.band}`} style={{ borderColor: css(style.color) }}>{BAND_LABEL[style.band]} risk</span>
              <span className="muted">at +{lead} h · valid {fmtUtc(cur.valid_time)}</span>
            </div>
            {(['35.5', '55.5'] as const).map((t, i) => (
              <div className="prob" key={t}>
                <div className="prob-line">
                  <span>Chance PM2.5 &gt; <b>{t}</b> µg/m³</span>
                  <b className="big">{pct(i ? t55 : t35)}</b>
                </div>
                <div className="meter" aria-hidden="true"><i style={{ width: `${(i ? t55 : t35) * 100}%`, background: css(markerStyle(i ? t55 : t35, i ? t55 : t35).color) }} /></div>
                <span className="muted small">{THRESHOLD_LABEL[t]}</span>
              </div>
            ))}
            <dl className="quant">
              <div><dt>Median forecast</dt><dd><b>{ug(tMed)}</b> µg/m³ <Category v={tMed} /></dd></div>
              <div><dt>80% interval</dt><dd>{ug(tLo)}–{ug(tHi)} µg/m³</dd></div>
              <div>
                <dt>Last observed</dt>
                <dd>
                  {obs.status === 'loading' && lastObs == null ? <span className="skeleton inline" aria-label="loading" /> : lastObs != null ? (<><b>{ug(lastObs)}</b> µg/m³ <Category v={lastObs} /></>) : <span className="muted">no recent observation</span>}
                </dd>
              </div>
            </dl>
          </section>

          <section className="chart-wrap">
            <h3>Forecast fan <span className="muted small">calibrated 80% interval · µg/m³</span></h3>
            {obs.status === 'loading' && <div className="skeleton chart-sk" aria-hidden="true" />}
            <div style={{ display: obs.status === 'loading' ? 'none' : undefined }}>
              <FanChart forecasts={forecast.forecasts} obs={obs.data} issueTime={forecast.issue_time} lastObs={lastObs} activeLead={lead} siteName={site.name} reduced={reduced} />
            </div>
            {obs.status === 'error' && (
              <p className="inline-error" role="alert">
                Recent observations unavailable ({obs.err}) <button className="link" onClick={() => load()}>retry</button>
              </p>
            )}
            {obs.status === 'ready' && obs.data.length === 0 && <p className="muted small">No observations were stored for this site around the forecast time; the fan starts at +1 h.</p>}
          </section>

          <footer className="muted small">
            Issued {fmtUtc(forecast.issue_time)} ({ageText(forecast.issue_time)}) · model {forecast.model_version}. Probabilities are calibrated and clipped to 2–98%; intervals are conformal-calibrated, validated on a held-out window only.
          </footer>
        </>
      )}
    </aside>
  )
}
