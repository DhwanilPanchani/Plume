import { useEffect, useRef, useState, useSyncExternalStore } from 'react'

const Q = '(prefers-reduced-motion: reduce)'
const sub = (cb: () => void) => {
  const m = window.matchMedia(Q)
  m.addEventListener?.('change', cb)
  return () => m.removeEventListener?.('change', cb)
}
/** True when the OS asks for reduced motion. All JS-driven animation (tweens, flyTo, pulses, deck transitions) checks this. */
export const usePrefersReducedMotion = () => useSyncExternalStore(sub, () => window.matchMedia(Q).matches, () => false)

const easeOutCubic = (t: number) => 1 - Math.pow(1 - t, 3)

/** Animates a numeric array toward `target` (retargeting mid-flight from the current values). Instant when reduced or length changes. */
export function useTween(target: number[], ms = 450, reduced = false): number[] {
  const [value, setValue] = useState(target)
  const cur = useRef(target)
  const key = target.join(',')
  useEffect(() => {
    const from = cur.current
    if (reduced || from.length !== target.length || ms <= 0) {
      cur.current = target
      setValue(target)
      return
    }
    let raf = 0
    const t0 = performance.now()
    const step = (now: number) => {
      const k = easeOutCubic(Math.min(1, (now - t0) / ms))
      cur.current = target.map((v, i) => from[i] + (v - from[i]) * k)
      setValue(cur.current)
      if (k < 1) raf = requestAnimationFrame(step)
    }
    raf = requestAnimationFrame(step)
    return () => cancelAnimationFrame(raf)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, ms, reduced])
  return value
}

export const useTweenNumber = (target: number, ms = 450, reduced = false) => useTween([target], ms, reduced)[0]
