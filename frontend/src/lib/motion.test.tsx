import { act, render, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { usePrefersReducedMotion, useTween } from './motion'

afterEach(() => vi.restoreAllMocks())

describe('useTween', () => {
  it('reduced motion: jumps straight to the new value (no intermediate frames)', () => {
    const { result, rerender } = renderHook(({ v }) => useTween(v, 500, true), { initialProps: { v: [0, 0] } })
    rerender({ v: [10, 20] })
    expect(result.current).toEqual([10, 20])
  })
  it('animates toward the target when motion is allowed, and finishes exactly on it', async () => {
    vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame', 'performance'] })
    const { result, rerender } = renderHook(({ v }) => useTween(v, 400, false), { initialProps: { v: [0] } })
    rerender({ v: [100] })
    await act(async () => { vi.advanceTimersByTime(120) })
    const mid = result.current[0]
    expect(mid).toBeGreaterThan(0)
    expect(mid).toBeLessThan(100)
    await act(async () => { vi.advanceTimersByTime(600) })
    expect(result.current[0]).toBe(100)
    vi.useRealTimers()
  })
})

describe('usePrefersReducedMotion', () => {
  it('reads the OS preference', () => {
    const mm = vi.spyOn(window, 'matchMedia').mockImplementation((q: string) => ({ matches: q.includes('reduce'), media: q, addEventListener() {}, removeEventListener() {} }) as unknown as MediaQueryList)
    let seen = false
    const Probe = () => ((seen = usePrefersReducedMotion()), null)
    render(<Probe />)
    expect(seen).toBe(true)
    mm.mockRestore()
  })
})
