import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { Site, SiteForecast } from '../lib/api'
import { leadOf } from '../lib/api'
import { BAND_LABEL, css, markerStyle, pct } from '../lib/color'

interface Props {
  sites: Site[]
  forecasts: Map<number, SiteForecast>
  lead: number
  selectedId: number | null
  onSelect: (id: number) => void
  reduced: boolean
}

export interface Row {
  site: Site
  p35?: number
  p55?: number
  severity: number
}

export function rowsFor(sites: Site[], forecasts: Map<number, SiteForecast>, lead: number): Row[] {
  return sites
    .map((site) => {
      const e = leadOf(forecasts.get(site.id), lead)?.exceedance
      const p35 = e?.['35.5']
      const p55 = e?.['55.5']
      return { site, p35, p55, severity: p35 === undefined ? -1 : markerStyle(p35, p55).severity }
    })
    .sort((a, b) => b.severity - a.severity || a.site.name.localeCompare(b.site.name))
}

/**
 * Keyboard-navigable alternative to the map (ARIA listbox): ↑/↓/Home/End move, Enter or Space selects; type to filter.
 * Rows re-order smoothly (FLIP) as the lead time changes.
 */
export function SiteList({ sites, forecasts, lead, selectedId, onSelect, reduced }: Props) {
  const [q, setQ] = useState('')
  const [active, setActive] = useState(0)
  const listRef = useRef<HTMLUListElement>(null)
  const prev = useRef(new Map<number, number>())

  const rows = useMemo(() => rowsFor(sites, forecasts, lead).filter((r) => r.site.name.toLowerCase().includes(q.trim().toLowerCase())), [sites, forecasts, lead, q])

  // FLIP: remember each row's top, then animate from the old position after the re-order.
  useLayoutEffect(() => {
    const el = listRef.current
    if (!el) return
    const now = new Map<number, number>()
    el.querySelectorAll<HTMLElement>('[data-id]').forEach((li) => now.set(Number(li.dataset.id), li.offsetTop))
    if (!reduced && prev.current.size) {
      el.querySelectorAll<HTMLElement>('[data-id]').forEach((li) => {
        const id = Number(li.dataset.id)
        const d = (prev.current.get(id) ?? now.get(id)!) - now.get(id)!
        if (d !== 0 && Math.abs(d) < 900) {
          li.style.transition = 'none'
          li.style.transform = `translateY(${d}px)`
          requestAnimationFrame(() => {
            li.style.transition = 'transform 320ms cubic-bezier(.2,.8,.2,1)'
            li.style.transform = ''
          })
        }
      })
    }
    prev.current = now
  }, [rows, reduced])

  const clamp = (i: number) => Math.min(rows.length - 1, Math.max(0, i))
  const act = clamp(active)
  const move = (i: number) => {
    setActive(clamp(i))
    requestAnimationFrame(() => listRef.current?.querySelector<HTMLElement>(`[data-index="${clamp(i)}"]`)?.scrollIntoView?.({ block: "nearest" }))
  }
  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') (e.preventDefault(), move(act + 1))
    else if (e.key === 'ArrowUp') (e.preventDefault(), move(act - 1))
    else if (e.key === 'Home') (e.preventDefault(), move(0))
    else if (e.key === 'End') (e.preventDefault(), move(rows.length - 1))
    else if ((e.key === 'Enter' || e.key === ' ') && rows[act]) (e.preventDefault(), onSelect(rows[act].site.id))
  }

  return (
    <div className="sitelist">
      <label className="search">
        <span className="sr-only">Filter sites by name</span>
        <input type="search" placeholder={`Filter ${sites.length} sites…`} value={q} onChange={(e) => (setQ(e.target.value), setActive(0))} />
      </label>
      <p className="sr-only" id="sitelist-help">Use up and down arrow keys to move through sites, Enter to open one.</p>
      {rows.length === 0 ? (
        <p className="muted pad">No site matches “{q}”.</p>
      ) : (
        <ul ref={listRef} role="listbox" tabIndex={0} aria-label={`Sites, ordered by risk at +${lead} hours`} aria-describedby="sitelist-help" aria-activedescendant={`site-opt-${rows[act]?.site.id}`} onKeyDown={onKey}>
          {rows.map((r, i) => {
            const st = markerStyle(r.p35, r.p55)
            const has = r.p35 !== undefined
            return (
              <li
                key={r.site.id}
                id={`site-opt-${r.site.id}`}
                role="option"
                aria-selected={selectedId === r.site.id}
                data-id={r.site.id}
                data-index={i}
                className={`${selectedId === r.site.id ? 'sel ' : ''}${i === act ? 'act' : ''}`}
                onClick={() => (setActive(i), onSelect(r.site.id))}
              >
                <span className="dot" style={{ background: css(st.color), boxShadow: has ? `0 0 0 3px ${css(st.color, 0.22)}` : 'none' }} aria-hidden="true" />
                <span className="nm">{r.site.name}</span>
                {has ? (
                  <span className="meta">
                    <span className={`band band-${st.band}`}>{BAND_LABEL[st.band]}</span>
                    <span className="nums">{pct(r.p35!)} · {pct(r.p55!)}</span>
                  </span>
                ) : (
                  <span className="meta"><span className="band band-none">No forecast</span></span>
                )}
                <span className="bar" aria-hidden="true"><i style={{ width: `${Math.max(0, st.severity) * 100}%`, background: css(st.color) }} /></span>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
