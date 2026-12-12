import { describe, expect, it } from 'vitest'
import { aqiCategory, truncate1 } from './aqi'

describe('EPA PM2.5 AQI categories (2024 breakpoints)', () => {
  it.each([
    [0, 'good'], [9.0, 'good'], [9.05, 'good'], [9.1, 'moderate'], [35.4, 'moderate'], [35.45, 'moderate'],
    [35.5, 'usg'], [55.4, 'usg'], [55.5, 'unhealthy'], [125.4, 'unhealthy'], [125.5, 'very-unhealthy'], [225.4, 'very-unhealthy'], [225.5, 'hazardous'], [500, 'hazardous'],
  ] as const)('%s µg/m³ -> %s', (v, id) => expect(aqiCategory(v).id).toBe(id))
  it('truncates to 0.1 like EPA (35.49 is still Moderate; 55.49 is still USG)', () => {
    expect(truncate1(35.49)).toBe(35.4)
    expect(aqiCategory(35.49).id).toBe('moderate')
    expect(aqiCategory(55.49).id).toBe('usg')
  })
  it('treats negatives as 0', () => expect(aqiCategory(-3).id).toBe('good'))
})
