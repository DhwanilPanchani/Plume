import { useRef, useState } from 'react'

interface Props {
  leads: number[]
  lead: number
  onChange: (lead: number) => void
  validLabel: string
  playing: boolean
  onTogglePlay: () => void
}

/**
 * Lead-time scrubber. The thumb follows the pointer continuously while dragging (so it feels fluid) and the forecast snaps to the
 * nearest available lead as soon as the thumb crosses the midpoint: the map and panels update live during the drag, and the thumb
 * settles on the detent on release. Keyboard: arrows / Home / End. Exposed as an ARIA slider.
 */
export function Scrubber({ leads, lead, onChange, validLabel, playing, onTogglePlay }: Props) {
  const track = useRef<HTMLDivElement>(null)
  const [dragPos, setDragPos] = useState<number | null>(null) // fractional index while dragging
  const n = leads.length
  const idx = Math.max(0, leads.indexOf(lead))
  const pos = dragPos ?? idx
  const pctOf = (i: number) => (n > 1 ? (i / (n - 1)) * 100 : 0)

  const fromPointer = (clientX: number) => {
    const r = track.current!.getBoundingClientRect()
    const f = Math.min(1, Math.max(0, (clientX - r.left) / r.width)) * (n - 1)
    setDragPos(f)
    const near = Math.round(f)
    if (leads[near] !== lead) onChange(leads[near])
  }

  const key = (e: React.KeyboardEvent) => {
    const step = (d: number) => {
      e.preventDefault()
      onChange(leads[Math.min(n - 1, Math.max(0, idx + d))])
    }
    if (e.key === 'ArrowRight' || e.key === 'ArrowUp') step(1)
    else if (e.key === 'ArrowLeft' || e.key === 'ArrowDown') step(-1)
    else if (e.key === 'Home') step(-n)
    else if (e.key === 'End') step(n)
  }

  return (
    <section className="scrubber" aria-label="Forecast lead time">
      <button className="play" onClick={onTogglePlay} aria-label={playing ? 'Pause lead-time animation' : 'Play through lead times'} aria-pressed={playing}>
        {playing ? (
          <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><rect x="3" y="2" width="3.5" height="12" rx="1" /><rect x="9.5" y="2" width="3.5" height="12" rx="1" /></svg>
        ) : (
          <svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true"><path d="M4 2.5v11l9-5.5z" /></svg>
        )}
      </button>
      <div className="scrub-main">
        <div className="scrub-head">
          <strong>+{lead} h</strong>
          <span>valid {validLabel}</span>
        </div>
        <div
          ref={track}
          className="scrub-track"
          onPointerDown={(e) => {
            e.currentTarget.setPointerCapture(e.pointerId)
            fromPointer(e.clientX)
          }}
          onPointerMove={(e) => e.buttons === 1 && dragPos !== null && fromPointer(e.clientX)}
          onPointerUp={() => setDragPos(null)}
          onPointerCancel={() => setDragPos(null)}
        >
          <div className="scrub-rail" />
          <div className="scrub-fill" style={{ width: `${pctOf(pos)}%`, transition: dragPos === null ? undefined : 'none' }} />
          {leads.map((l, i) => (
            <button
              key={l}
              className={`scrub-tick${i <= idx ? ' on' : ''}`}
              style={{ left: `${pctOf(i)}%` }}
              tabIndex={-1}
              onClick={(e) => {
                e.stopPropagation()
                onChange(l)
              }}
              onPointerDown={(e) => e.stopPropagation()}
              aria-label={`${l} hours ahead`}
            >
              <span>+{l}h</span>
            </button>
          ))}
          <div
            className={`scrub-thumb${dragPos !== null ? ' dragging' : ''}`}
            style={{ left: `${pctOf(pos)}%`, transition: dragPos === null ? undefined : 'none' }}
            role="slider"
            tabIndex={0}
            aria-label="Forecast lead time"
            aria-valuemin={leads[0]}
            aria-valuemax={leads[n - 1]}
            aria-valuenow={lead}
            aria-valuetext={`${lead} hours ahead, valid ${validLabel}`}
            onKeyDown={key}
          />
        </div>
      </div>
    </section>
  )
}
