import { crossfade } from '../lib/radar'
import { css } from '../lib/color'
import { fmtUtc } from '../lib/format'
import type { Radar } from '../lib/useRadar'

/**
 * The historical smoke/wind radar control. It is deliberately NOT the per-site forecast lead scrubber: different purpose (archived
 * model output over the whole map, 169 real timestamps), different place, different wording ("archive", real UTC times).
 */
export function RadarControl({ radar, reduced }: { radar: Radar; reduced: boolean }) {
  const { enabled, setEnabled, smokeOn, setSmokeOn, windOn, setWindOn, load, engine } = radar
  const frames = load.manifest?.frames ?? []
  const pos = engine?.pos ?? 0
  const { a, b, alpha } = engine ? crossfade(pos, frames.length || 1) : { a: 0, b: 0, alpha: 0 }
  const shown = alpha > 0.5 ? b : a // the real frame that dominates what is on screen right now
  const status = engine ? engine.cache.status(shown) : 'idle'

  return (
    <div className="radar-wrap">
      {!enabled ? (
        <button className="radar-pill" onClick={() => setEnabled(true)} aria-pressed={false}>
          <span className="radar-dot" aria-hidden="true" /> Smoke radar <span className="muted small">archive</span>
        </button>
      ) : (
        <section className="radar" aria-label="Historical smoke and wind radar">
          <header>
            <div>
              <h2>Smoke &amp; wind radar</h2>
              <p className="muted small">Archived HRRR-Smoke model output, Aug 2023. Not a forecast.</p>
            </div>
            <button className="icon-btn" onClick={() => setEnabled(false)} aria-label="Hide smoke radar">
              <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="m3 3 10 10M13 3 3 13" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" /></svg>
            </button>
          </header>

          {load.status === 'loading' && <p className="radar-note" role="status">Loading the radar index…</p>}
          {load.status === 'error' && (
            <p className="radar-note warn" role="alert">
              Radar unavailable: {load.error} The rest of the dashboard is unaffected. <button className="link" onClick={radar.retry}>Retry</button>
            </p>
          )}

          {load.status === 'ready' && engine && (
            <>
              <div className="radar-toggles" role="group" aria-label="Radar layers">
                <label><input type="checkbox" checked={smokeOn} onChange={(e) => setSmokeOn(e.target.checked)} /> Smoke</label>
                <label><input type="checkbox" checked={windOn} onChange={(e) => setWindOn(e.target.checked)} /> Wind</label>
              </div>

              <div className="radar-time" aria-live="polite">
                <strong>{fmtUtc(frames[shown].time)}</strong>
                <span className="muted small">
                  frame {shown + 1} of {frames.length}
                  {alpha > 0 && alpha < 1 ? ` · fading ${a === shown ? 'to' : 'from'} ${fmtUtc(frames[a === shown ? b : a].time).split(', ').pop()}` : ''}
                </span>
              </div>

              <div className="radar-row">
                <button className="icon-btn" onClick={() => engine.step(-1)} aria-label="Previous frame" disabled={Math.round(pos) <= 0}>
                  <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M10.5 3 5 8l5.5 5" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" /></svg>
                </button>
                <button className="icon-btn play" onClick={() => (engine.playing ? engine.pause() : engine.play())} disabled={reduced} aria-label={engine.playing ? 'Pause radar' : 'Play radar'} title={reduced ? 'Autoplay is off (reduced motion)' : undefined}>
                  {engine.playing ? (
                    <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M5 3v10M11 3v10" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" /></svg>
                  ) : (
                    <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M5 3l8 5-8 5z" fill="currentColor" /></svg>
                  )}
                </button>
                <button className="icon-btn" onClick={() => engine.step(1)} aria-label="Next frame" disabled={Math.round(pos) >= frames.length - 1}>
                  <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M5.5 3 11 8l-5.5 5" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" /></svg>
                </button>
                <input
                  className="radar-slider"
                  type="range"
                  min={0}
                  max={frames.length - 1}
                  step={1}
                  value={Math.round(pos)}
                  onChange={(e) => engine.scrubTo(Number(e.target.value))}
                  aria-label="Radar time"
                  aria-valuetext={fmtUtc(frames[shown].time)}
                />
              </div>
              <div className="radar-ends muted small" aria-hidden="true"><span>{fmtUtc(frames[0].time).split(', ').slice(1, 2)}</span><span>{fmtUtc(frames[frames.length - 1].time).split(', ').slice(1, 2)}</span></div>

              {status === 'loading' && <p className="radar-note" role="status">Loading this frame…</p>}
              {status === 'error' && (
                <p className="radar-note warn" role="alert">This frame couldn’t be loaded. <button className="link" onClick={() => engine.scrubTo(shown)}>Retry</button></p>
              )}
              {engine.buffering && <p className="radar-note" role="status">Buffering the next frame…</p>}
              {engine.manifest && status === 'ready' && engine.cache.get(shown) && (!engine.cache.get(shown)!.smoke || !engine.cache.get(shown)!.wind) && (
                <p className="radar-note warn" role="status">Part of this frame is missing ({!engine.cache.get(shown)!.smoke ? 'smoke' : 'wind'}); showing what loaded.</p>
              )}
              {reduced && <p className="radar-note muted small">Reduced motion: autoplay and particle motion are off. Step through frames; wind is shown as still streaks.</p>}

              {smokeOn && (
                <ul className="radar-legend" aria-label="Smoke legend, PM2.5 µg/m³ (AQI categories)">
                  {load.manifest!.smoke.legend.slice(1).map((l) => (
                    <li key={l.label}><i style={{ background: css(l.rgb as [number, number, number]) }} aria-hidden="true" />{l.label} <span className="muted">≥{l.min_ugm3}</span></li>
                  ))}
                </ul>
              )}
            </>
          )}
        </section>
      )}
    </div>
  )
}
