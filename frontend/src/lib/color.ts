// Exceedance probability -> marker color/size. Pure functions (unit-tested): the map, the site list and the legend all use them.
//
// The ramp is viridis-like (blue-violet -> teal -> lime -> yellow): luminance rises monotonically, so it stays ordered for
// deuteranopia/protanopia/tritanopia and in greyscale, it avoids red/green opposition, and on a dark basemap "brighter = worse".
// Color is never the only channel: every site also gets a text risk band and a size.

export type RGB = [number, number, number]

export const RAMP: ReadonlyArray<readonly [number, RGB]> = [
  [0.0, [0x46, 0x32, 0x7e]],
  [0.25, [0x36, 0x5c, 0x8d]],
  [0.5, [0x1f, 0xa1, 0x87]],
  [0.75, [0x9f, 0xda, 0x3a]],
  [1.0, [0xfd, 0xe7, 0x25]],
]

/** neutral for sites with no forecast */
export const NO_DATA: RGB = [0x6b, 0x72, 0x80]

const clamp01 = (x: number) => (Number.isFinite(x) ? Math.min(1, Math.max(0, x)) : 0)

/**
 * One 0..1 severity from both threshold probabilities. P(>55.5) <= P(>35.5) always, so "the worse of the two" has to weigh
 * them: being near-certain of USG (35.5) reads as 0.6, and the Unhealthy (55.5) probability takes over once it exceeds that.
 * severity = max(0.6 * p35.5, p55.5)
 */
export function severity(p35: number, p55: number): number {
  return Math.max(0.6 * clamp01(p35), clamp01(p55))
}

export function rampColor(t: number): RGB {
  const x = clamp01(t)
  for (let i = 1; i < RAMP.length; i++) {
    const [t1, c1] = RAMP[i]
    if (x <= t1) {
      const [t0, c0] = RAMP[i - 1]
      const f = (x - t0) / (t1 - t0)
      return [0, 1, 2].map((k) => Math.round(c0[k] + (c1[k] - c0[k]) * f)) as RGB
    }
  }
  return [...RAMP[RAMP.length - 1][1]] as RGB
}

export type RiskBand = 'low' | 'watch' | 'elevated' | 'high' | 'severe'
export const BAND_LABEL: Record<RiskBand, string> = { low: 'Low', watch: 'Watch', elevated: 'Elevated', high: 'High', severe: 'Severe' }

/** Text/shape channel for the same information (so color is not required): driven by which threshold is likely. */
export function riskBand(p35: number, p55: number): RiskBand {
  const a = clamp01(p35)
  const b = clamp01(p55)
  if (b >= 0.5) return 'severe'
  if (b >= 0.2 || a >= 0.8) return 'high'
  if (a >= 0.5 || b >= 0.08) return 'elevated'
  if (a >= 0.2) return 'watch'
  return 'low'
}

export interface MarkerStyle {
  severity: number
  color: RGB
  radius: number
  band: RiskBand
}

export function markerStyle(p35: number | undefined, p55: number | undefined): MarkerStyle {
  if (p35 === undefined || p55 === undefined || !Number.isFinite(p35) || !Number.isFinite(p55)) {
    return { severity: 0, color: NO_DATA, radius: 6, band: 'low' }
  }
  const s = severity(p35, p55)
  return { severity: s, color: rampColor(s), radius: 7 + 11 * s, band: riskBand(p35, p55) }
}

export const css = (c: RGB, a = 1) => `rgba(${c[0]}, ${c[1]}, ${c[2]}, ${a})`

/** WCAG relative luminance (0..1) */
export function luminance([r, g, b]: RGB): number {
  const f = (v: number) => {
    const s = v / 255
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4)
  }
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b)
}

/** The forecaster clips exceedance probabilities to [0.02, 0.98] (it has no information beyond its outer quantiles): say so. */
export const pct = (p: number) => {
  if (!Number.isFinite(p)) return '—'
  if (p <= 0.0201) return '≤2%'
  if (p >= 0.9799) return '≥98%'
  return `${Math.round(p * 100)}%`
}
