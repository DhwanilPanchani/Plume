import { describe, expect, it } from 'vitest'
import { NO_DATA, RAMP, luminance, markerStyle, pct, rampColor, riskBand, severity } from './color'

describe('severity: the worse of the two thresholds', () => {
  it('weights P(>35.5) at 0.6 so certain-USG sits mid-scale and P(>55.5) takes over above it', () => {
    expect(severity(1, 0)).toBeCloseTo(0.6)
    expect(severity(0.5, 0)).toBeCloseTo(0.3)
    expect(severity(1, 0.8)).toBeCloseTo(0.8)
    expect(severity(0.2, 0.9)).toBeCloseTo(0.9)
  })
  it('is monotone in both inputs and clamped to [0,1]', () => {
    for (let a = 0; a <= 1; a += 0.1) for (let b = 0; b <= a; b += 0.1) {
      expect(severity(a + 0.05, b)).toBeGreaterThanOrEqual(severity(a, b) - 1e-12)
      expect(severity(a, b + 0.05)).toBeGreaterThanOrEqual(severity(a, b) - 1e-12)
    }
    expect(severity(5, 5)).toBe(1)
    expect(severity(-1, -1)).toBe(0)
    expect(severity(NaN, NaN)).toBe(0)
  })
})

describe('rampColor', () => {
  it('hits the stops exactly and interpolates between them', () => {
    for (const [t, c] of RAMP) expect(rampColor(t)).toEqual(c)
    const mid = rampColor(0.125)
    expect(mid[0]).toBe(Math.round((0x46 + 0x36) / 2))
    expect(mid[2]).toBe(Math.round((0x7e + 0x8d) / 2))
  })
  it('clamps out-of-range input', () => {
    expect(rampColor(-3)).toEqual(RAMP[0][1])
    expect(rampColor(7)).toEqual(RAMP[RAMP.length - 1][1])
  })
  it('luminance rises monotonically along the ramp (ordered for any color vision and in greyscale)', () => {
    let prev = -1
    for (let t = 0; t <= 1.0001; t += 0.05) {
      const l = luminance(rampColor(t))
      expect(l).toBeGreaterThanOrEqual(prev - 1e-9)
      prev = l
    }
  })
  it('avoids red/green opposition: no stop is dominated by pure red or pure green', () => {
    for (const [, [r, g, b]] of RAMP) {
      expect(r > 200 && g < 80 && b < 80).toBe(false) // saturated red
      expect(g > 200 && r < 80 && b < 80).toBe(false) // saturated green
    }
  })
})

describe('markerStyle: exceedance -> color/size/band', () => {
  it('low probabilities are dim and small; high are bright and large', () => {
    const lo = markerStyle(0.02, 0.02)
    const hi = markerStyle(0.98, 0.9)
    expect(luminance(hi.color)).toBeGreaterThan(luminance(lo.color))
    expect(hi.radius).toBeGreaterThan(lo.radius)
    expect(lo.band).toBe('low')
    expect(hi.band).toBe('severe')
  })
  it('radius spans 7..18 px', () => {
    expect(markerStyle(0, 0).radius).toBe(7)
    expect(markerStyle(1, 1).radius).toBe(18)
  })
  it('the 55.5 threshold dominates when it is the likelier-severe one (same P35, different P55 -> different color)', () => {
    expect(markerStyle(0.9, 0.05).color).not.toEqual(markerStyle(0.9, 0.8).color)
    expect(markerStyle(0.9, 0.8).severity).toBeGreaterThan(markerStyle(0.9, 0.05).severity)
  })
  it('missing data renders neutral grey, not as zero risk', () => {
    expect(markerStyle(undefined, undefined).color).toEqual(NO_DATA)
    expect(markerStyle(NaN, 0.1).color).toEqual(NO_DATA)
  })
})

describe('riskBand (the non-color channel)', () => {
  it.each([
    [0.02, 0.02, 'low'],
    [0.25, 0.02, 'watch'],
    [0.55, 0.02, 'elevated'],
    [0.85, 0.1, 'high'],
    [0.9, 0.5, 'severe'],
    [0.6, 0.2, 'high'],
  ] as const)('P35=%s P55=%s -> %s', (a, b, band) => expect(riskBand(a, b)).toBe(band))
})

describe('pct', () => {
  it('states the forecaster clipping instead of showing a false 0%/100%', () => {
    expect(pct(0.02)).toBe('≤2%')
    expect(pct(0.98)).toBe('≥98%')
    expect(pct(0.5)).toBe('50%')
    expect(pct(0.234)).toBe('23%')
    expect(pct(NaN)).toBe('—')
  })
})
