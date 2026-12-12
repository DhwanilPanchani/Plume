// US EPA AQI categories for PM2.5 (24-h style breakpoints, µg/m³), as revised in 2024 (effective 2024-05-06; checked against EPA's
// "PM NAAQS Air Quality Index fact sheet", Feb 2024). The two thresholds the forecaster emits, 35.5 and 55.5, are the starts of
// "Unhealthy for Sensitive Groups" and "Unhealthy" and did not change in the revision.

export interface AqiCategory {
  id: 'good' | 'moderate' | 'usg' | 'unhealthy' | 'very-unhealthy' | 'hazardous'
  label: string
  /** inclusive lower bound, µg/m³ */
  min: number
  /** official AQI color: used only as a swatch next to the text label, never as the sole signal */
  color: string
}

export const AQI_CATEGORIES: readonly AqiCategory[] = [
  { id: 'good', label: 'Good', min: 0, color: '#00e400' },
  { id: 'moderate', label: 'Moderate', min: 9.1, color: '#ffff00' },
  { id: 'usg', label: 'Unhealthy for Sensitive Groups', min: 35.5, color: '#ff7e00' },
  { id: 'unhealthy', label: 'Unhealthy', min: 55.5, color: '#ff0000' },
  { id: 'very-unhealthy', label: 'Very Unhealthy', min: 125.5, color: '#8f3f97' },
  { id: 'hazardous', label: 'Hazardous', min: 225.5, color: '#7e0023' },
]

/** EPA truncates (does not round) concentrations to 0.1 µg/m³ before applying breakpoints. */
export function truncate1(x: number): number {
  return Math.floor(x * 10 + 1e-9) / 10
}

export function aqiCategory(pm25: number): AqiCategory {
  const v = truncate1(Math.max(0, pm25))
  let cat = AQI_CATEGORIES[0]
  for (const c of AQI_CATEGORIES) if (v >= c.min) cat = c
  return cat
}

export const THRESHOLDS = [35.5, 55.5] as const
export const THRESHOLD_LABEL: Record<string, string> = { '35.5': 'Unhealthy for Sensitive Groups', '55.5': 'Unhealthy' }
