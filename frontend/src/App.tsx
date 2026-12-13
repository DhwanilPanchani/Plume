import { useEffect, useMemo, useState } from 'react'
import { BriefingBox, BriefingView } from './components/Briefing'
import { RadarControl } from './components/RadarControl'
import { RadarLayers, type MapHandle } from './components/RadarLayers'
import { useRadar } from './lib/useRadar'
import { DetailPanel } from './components/DetailPanel'
import { Legend } from './components/Legend'
import { MapView } from './components/MapView'
import { Scrubber } from './components/Scrubber'
import { SiteList } from './components/SiteList'
import { ErrorState, LoadingState, NoSitesState } from './components/States'
import { layoutFocus, layoutLead, type Layout } from './lib/briefing'
import { ageText, fmtUtc, fmtUtcTime } from './lib/format'
import { usePrefersReducedMotion } from './lib/motion'
import { useDashboard } from './lib/useDashboard'

const DEFAULT_LEADS = [1, 3, 6, 12]
const STALE_HOURS = 12

export function App() {
  const { state, reload, retry } = useDashboard()
  const reduced = usePrefersReducedMotion()
  const radar = useRadar(reduced)
  const [mapHandle, setMapHandle] = useState<MapHandle | null>(null)
  // deep link: ?site=23&lead=12 (kept in sync with the UI so a view can be shared or bookmarked)
  const [lead, setLead] = useState(() => Number(new URLSearchParams(location.search).get('lead')) || 6)
  const [selectedId, setSelectedId] = useState<number | null>(() => Number(new URLSearchParams(location.search).get('site')) || null)
  const [playing, setPlaying] = useState(false)
  const [briefing, setBriefing] = useState<{ layout: Layout; request: string; recorded?: boolean } | null>(null)
  const [narrow, setNarrow] = useState(() => window.matchMedia('(max-width: 900px)').matches)

  useEffect(() => {
    const m = window.matchMedia('(max-width: 900px)')
    const f = () => setNarrow(m.matches)
    m.addEventListener('change', f)
    return () => m.removeEventListener('change', f)
  }, [])

  const leads = useMemo(() => {
    const s = new Set<number>()
    state.forecasts.forEach((f) => f.forecasts.forEach((l) => s.add(l.lead_h)))
    return s.size ? [...s].sort((a, b) => a - b) : DEFAULT_LEADS
  }, [state.forecasts])
  useEffect(() => {
    if (!leads.includes(lead)) setLead(leads.includes(6) ? 6 : leads[0])
  }, [leads, lead])

  useEffect(() => {
    const q = new URLSearchParams()
    q.set('lead', String(lead))
    if (selectedId) q.set('site', String(selectedId))
    history.replaceState(null, '', `?${q}`)
  }, [lead, selectedId])

  useEffect(() => {
    if (!playing) return
    const t = setInterval(() => setLead((l) => leads[(Math.max(0, leads.indexOf(l)) + 1) % leads.length]), 1700)
    return () => clearInterval(t)
  }, [playing, leads])

  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === 'Escape' && setSelectedId(null)
    window.addEventListener('keydown', k)
    return () => window.removeEventListener('keydown', k)
  }, [])

  const newest = useMemo(() => {
    let t = 0
    let iso = ''
    state.forecasts.forEach((f) => {
      const x = new Date(f.issue_time).getTime()
      if (x > t) ((t = x), (iso = f.issue_time))
    })
    return iso
  }, [state.forecasts])
  const site = state.sites.find((s) => s.id === selectedId) ?? null
  const archived = newest && (Date.now() - new Date(newest).getTime()) / 3_600_000 > STALE_HOURS
  const validLabel = newest ? fmtUtc(new Date(new Date(newest).getTime() + lead * 3_600_000)) : `+${lead} h`
  const withForecast = state.sites.filter((s) => state.forecasts.has(s.id)).length
  const siteIds = useMemo(() => new Set(state.sites.map((s) => s.id)), [state.sites])
  const applyLayout = (layout: Layout, request: string, recorded?: boolean) => {
    setBriefing({ layout, request, recorded })
    setPlaying(false)
    const l = layoutLead(layout)
    if (l && leads.includes(l)) setLead(l)
    const f = layoutFocus(layout)
    if (f) setSelectedId(f)
  }
  const focusSite = (id: number, l?: number) => {
    setSelectedId(id)
    if (l && leads.includes(l)) setLead(l)
  }
  const inset = { left: narrow ? 0 : 360, right: site && !narrow ? 430 : 0 }

  return (
    <div className="app" style={{ '--inset-l': `${inset.left + (narrow ? 0 : 14)}px`, '--inset-r': `${inset.right + 14}px` } as React.CSSProperties}>
      <main>
        <MapView sites={state.sites} forecasts={state.forecasts} lead={lead} selectedId={selectedId} onSelect={setSelectedId} reduced={reduced} inset={inset} onReady={setMapHandle} />
      </main>

      <aside className="panel left" aria-label="Sites">
        <header className="brand">
          <div className="logo" aria-hidden="true"><i /><i /><i /></div>
          <div>
            <h1>Plume</h1>
            <p className="muted">Wildfire-smoke exceedance forecast</p>
          </div>
          <button className={`icon-btn${state.refreshing ? ' spin' : ''}`} onClick={() => void reload()} aria-label="Refresh forecasts" title="Refresh">
            <svg viewBox="0 0 16 16" width="15" height="15" aria-hidden="true"><path d="M13.5 8a5.5 5.5 0 1 1-1.8-4.07M13.5 2.5v3h-3" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" /></svg>
          </button>
        </header>

        {state.status === 'loading' && <LoadingState />}
        {state.status === 'error' && state.error && <ErrorState error={state.error} onRetry={retry} />}
        {state.status === 'ready' && state.sites.length === 0 && <NoSitesState />}
        {state.status === 'ready' && state.sites.length > 0 && (
          <>
            <p className="status muted small" aria-live="polite">
              {state.sites.length} sites · {withForecast} with forecasts{state.updatedAt ? ` · updated ${fmtUtcTime(state.updatedAt)}` : ''}
            </p>
            {state.stale && (
              <p className="banner warn" role="alert">
                Couldn’t refresh ({state.stale.message}). Showing data from {state.updatedAt ? fmtUtcTime(state.updatedAt) : 'earlier'}. <button className="link" onClick={() => void reload()}>Retry</button>
              </p>
            )}
            {archived && (
              <p className="banner warn" role="status">
                <b>Archived forecast.</b> The newest stored run was issued {fmtUtc(newest)} ({ageText(newest)}). Run <code>bin/forecast run</code> for current data.
              </p>
            )}
            {withForecast === 0 && <p className="banner" role="status">No forecasts have been issued for these sites yet. Run <code>bin/forecast run</code>.</p>}
            <BriefingBox siteIds={siteIds} onLayout={applyLayout} />
            {briefing ? (
              <BriefingView layout={briefing.layout} request={briefing.request} recorded={briefing.recorded} sites={state.sites} forecasts={state.forecasts} selectedId={selectedId} onSelect={setSelectedId} onFocus={focusSite} onClose={() => setBriefing(null)} reduced={reduced} />
            ) : (
              <SiteList sites={state.sites} forecasts={state.forecasts} lead={lead} selectedId={selectedId} onSelect={setSelectedId} reduced={reduced} />
            )}
          </>
        )}
        <footer className="credits">
          Map © <a href="https://openfreemap.org" target="_blank" rel="noreferrer">OpenFreeMap</a> · © <a href="https://openmaptiles.org/" target="_blank" rel="noreferrer">OpenMapTiles</a> · data © <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noreferrer">OpenStreetMap</a> contributors
        </footer>
      </aside>

      {site && (
        <div className="panel right" key="detail">
          <DetailPanel site={site} forecast={state.forecasts.get(site.id)} lead={lead} onClose={() => setSelectedId(null)} reduced={reduced} />
        </div>
      )}

      {radar.enabled && radar.engine && mapHandle && radar.load.status === 'ready' && (
        <RadarLayers engine={radar.engine} handle={mapHandle} smokeOn={radar.smokeOn} windOn={radar.windOn} reduced={reduced} />
      )}
      <RadarControl radar={radar} reduced={reduced} />

      {state.status === 'ready' && state.sites.length > 0 && (
        <>
          <Scrubber leads={leads} lead={lead} onChange={setLead} validLabel={validLabel} playing={playing} onTogglePlay={() => setPlaying((p) => !p)} />
          <Legend />
        </>
      )}
    </div>
  )
}
