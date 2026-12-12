import { area, curveMonotoneX, line } from 'd3-shape'
import { scaleLinear, scaleSqrt } from 'd3-scale'
import { useMemo } from 'react'
import type { LeadForecast, ObsPoint } from '../lib/api'
import { aqiCategory, AQI_CATEGORIES } from '../lib/aqi'
import { useTween } from '../lib/motion'

const W = 460
const H = 280
const M = { l: 44, r: 10, t: 12, b: 28 }
const Q_KEYS = ['q0.02', 'q0.1', 'q0.2', 'q0.5', 'q0.8', 'q0.9', 'q0.98'] as const

interface Props {
  forecasts: LeadForecast[]
  obs: ObsPoint[]
  issueTime: string
  lastObs?: number | null
  activeLead: number
  siteName?: string
  reduced?: boolean
}

interface Row {
  h: number
  q: number[] // Q_KEYS order
}

const hoursFrom = (iso: string, issue: number) => (new Date(iso).getTime() - issue) / 3_600_000

/**
 * Quantile "fan": the 2–98 %, 10–90 % and 20–80 % bands and the median (p50) of the calibrated forecast over the lead horizon,
 * emerging from the last observation, with recent observed PM2.5 (µg/m³) and the EPA AQI breakpoints as reference lines.
 * Values tween when the data changes; a visually hidden table carries the same numbers for screen readers.
 */
export function FanChart({ forecasts, obs, issueTime, lastObs, activeLead, siteName, reduced = false }: Props) {
  const issue = new Date(issueTime).getTime()
  const sorted = useMemo(() => [...forecasts].sort((a, b) => a.lead_h - b.lead_h), [forecasts])
  const target = useMemo(() => {
    const rows: Row[] = []
    if (lastObs != null && Number.isFinite(lastObs)) rows.push({ h: 0, q: Q_KEYS.map(() => lastObs) })
    for (const f of sorted) rows.push({ h: f.lead_h, q: Q_KEYS.map((k) => f.quantiles[k] ?? NaN) })
    return rows
  }, [sorted, lastObs])
  const flat = useTween(
    target.flatMap((r) => r.q),
    500,
    reduced,
  )
  const rows: Row[] = target.map((r, i) => ({ h: r.h, q: flat.slice(i * Q_KEYS.length, (i + 1) * Q_KEYS.length) }))

  const obsPts = useMemo(() => obs.map((o) => ({ h: hoursFrom(o.ts, issue), v: o.pm25 })).filter((o) => o.h >= -12.5 && o.h <= 12.5), [obs, issue])
  const maxV = Math.max(60, ...target.map((r) => r.q[6] || 0), ...obsPts.map((o) => o.v))
  const x = scaleLinear().domain([-12, 12.5]).range([M.l, W - M.r])
  const y = scaleSqrt().domain([0, maxV * 1.08]).range([H - M.b, M.t])
  // 35.5 and 55.5 sit close together on the sqrt axis; their dashed lines carry their own labels, so only the other breakpoints get numeric ticks
  const yTicks = [0, ...AQI_CATEGORIES.slice(1).map((c) => c.min)].filter((v) => v <= maxV * 1.08)
  const tickLabels = yTicks.filter((v) => v !== 35.5 && v !== 55.5)

  const band = (lo: number, hi: number) =>
    area<Row>()
      .x((d) => x(d.h))
      .y0((d) => y(d.q[lo]))
      .y1((d) => y(d.q[hi]))
      .curve(curveMonotoneX)(rows) ?? ''
  const med = line<Row>().x((d) => x(d.h)).y((d) => y(d.q[3])).curve(curveMonotoneX)(rows) ?? ''
  const pastObs = obsPts.filter((o) => o.h <= 0)
  const futureObs = obsPts.filter((o) => o.h > 0)
  const obsLine = line<{ h: number; v: number }>().x((d) => x(d.h)).y((d) => y(d.v)).curve(curveMonotoneX)(pastObs) ?? ''

  const active = rows.find((r) => r.h === activeLead)
  const last = sorted[sorted.length - 1]
  const label = last
    ? `PM2.5 forecast fan chart${siteName ? ` for ${siteName}` : ''}, micrograms per cubic meter. Median ${fmt(sorted[0].quantiles['q0.5'])} at +${sorted[0].lead_h} hour to ${fmt(last.quantiles['q0.5'])} at +${last.lead_h} hours; 80 percent interval at +${last.lead_h} hours ${fmt(last.quantiles['q0.1'])} to ${fmt(last.quantiles['q0.9'])}, category ${aqiCategory(last.quantiles['q0.5']).label}.`
    : 'No forecast'

  return (
    <figure className="fan">
      <svg viewBox={`0 0 ${W} ${H}`} role="img" aria-label={label} data-testid="fan-chart">
        <defs>
          <clipPath id="fan-reveal">
            <rect className="fan-reveal" x={M.l - 2} y={0} width={W} height={H} />
          </clipPath>
        </defs>
        {/* AQI breakpoints */}
        {yTicks.map((v) => (
          <g key={v}>
            <line x1={M.l} x2={W - M.r} y1={y(v)} y2={y(v)} className={v === 35.5 || v === 55.5 ? 'fan-thr' : 'fan-grid'} />
            {tickLabels.includes(v) && (
              <text x={M.l - 6} y={y(v)} className="fan-tick" textAnchor="end" dominantBaseline="middle">
                {v === 0 ? '0' : v}
              </text>
            )}
          </g>
        ))}
        <text x={M.l + 4} y={y(35.5) + 12} className="fan-thr-label">
          35.5 Unhealthy for Sensitive Groups
        </text>
        {maxV * 1.08 >= 55.5 && (
          <text x={M.l + 4} y={y(55.5) - 4} className="fan-thr-label">
            55.5 Unhealthy
          </text>
        )}
        {[-12, -6, 0, 6, 12].map((h) => (
          <text key={h} x={x(h)} y={H - 9} className="fan-tick" textAnchor="middle">
            {h === 0 ? 'issue' : `${h > 0 ? '+' : '−'}${Math.abs(h)}h`}
          </text>
        ))}
        <line x1={x(0)} x2={x(0)} y1={M.t} y2={H - M.b} className="fan-issue" />
        <text x={M.l - 34} y={M.t + 2} className="fan-axis-title" transform={`rotate(-90 ${M.l - 34} ${M.t + 2})`} textAnchor="end">
          PM2.5 (µg/m³)
        </text>

        <g clipPath="url(#fan-reveal)">
          {rows.length > 1 && (
            <>
              <path d={band(0, 6)} className="fan-band fan-band-96" data-testid="fan-band-96" />
              <path d={band(1, 5)} className="fan-band fan-band-80" data-testid="fan-band-80" />
              <path d={band(2, 4)} className="fan-band fan-band-60" data-testid="fan-band-60" />
              <path d={med} className="fan-median" data-testid="fan-median" />
            </>
          )}
          {pastObs.length > 1 && <path d={obsLine} className="fan-obs" data-testid="fan-obs" />}
          {pastObs.map((o) => (
            <circle key={o.h} cx={x(o.h)} cy={y(o.v)} r={2} className="fan-obs-dot" />
          ))}
          {futureObs.map((o) => (
            <circle key={o.h} cx={x(o.h)} cy={y(o.v)} r={3} className="fan-obs-after" />
          ))}
        </g>

        {/* active lead marker: slides with the scrubber */}
        {active && (
          <g className="fan-active" style={{ transform: `translateX(${x(active.h)}px)` }} data-testid="fan-active">
            <line y1={M.t} y2={H - M.b} className="fan-active-line" />
            <text y={M.t - 1} x={x(active.h) > W - 70 ? 4 : 0} className="fan-active-label" textAnchor={x(active.h) > W - 70 ? 'end' : 'middle'} data-testid="fan-active-label">+{active.h} h forecast</text>
            {[1, 3, 5].map((k) => (
              <circle key={k} cy={y(active.q[k])} r={k === 3 ? 5 : 3.5} className={k === 3 ? 'fan-dot-med' : 'fan-dot'} style={{ transform: 'none' }} />
            ))}
          </g>
        )}
      </svg>
      <figcaption className="fan-legend">
        <span><i className="sw sw-96" />2–98%</span>
        <span><i className="sw sw-80" />10–90%</span>
        <span><i className="sw sw-60" />20–80%</span>
        <span><i className="sw sw-med" />median</span>
        <span><i className="sw sw-obs" />observed</span>
        {futureObs.length > 0 && <span><i className="sw sw-after" />observed since issue</span>}
      </figcaption>
      <table className="sr-only">
        <caption>Forecast PM2.5 in µg/m³{siteName ? ` for ${siteName}` : ''}</caption>
        <thead>
          <tr><th>Lead (h)</th><th>10th percentile</th><th>Median</th><th>90th percentile</th></tr>
        </thead>
        <tbody>
          {sorted.map((f) => (
            <tr key={f.lead_h}>
              <td>{f.lead_h}</td>
              <td>{fmt(f.quantiles['q0.1'])}</td>
              <td>{fmt(f.quantiles['q0.5'])}</td>
              <td>{fmt(f.quantiles['q0.9'])}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </figure>
  )
}

const fmt = (v: number | undefined) => (v === undefined || !Number.isFinite(v) ? 'n/a' : v >= 100 ? v.toFixed(0) : v.toFixed(1))
