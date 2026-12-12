import { RAMP, css } from '../lib/color'

export function Legend() {
  const grad = `linear-gradient(90deg, ${RAMP.map(([t, c]) => `${css(c)} ${t * 100}%`).join(', ')})`
  return (
    <div className="legend" aria-label="Marker legend">
      <div className="legend-title">Risk of exceeding PM2.5 thresholds</div>
      <div className="legend-bar" style={{ background: grad }} aria-hidden="true" />
      <div className="legend-ticks" aria-hidden="true"><span>low</span><span>watch</span><span>elevated</span><span>high</span><span>severe</span></div>
      <p className="muted small">Color + size = max(0.6·P(&gt;35.5), P(&gt;55.5)). Brighter and larger is worse. Grey = no forecast.</p>
      <p className="muted small">Only +1, +3, +6 and +12 h are modelled. Colours ease between them for readability; every number shown is the real forecast for the lead labeled.</p>
    </div>
  )
}
