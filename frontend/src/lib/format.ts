const dtf = new Intl.DateTimeFormat('en-US', { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hour12: false, timeZone: 'UTC' })
const tf = new Intl.DateTimeFormat('en-US', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone: 'UTC' })

/** "Tue, Aug 29, 18:00 UTC" */
export const fmtUtc = (iso: string | Date) => `${dtf.format(new Date(iso)).replace(/,?\s(\d{2}:\d{2})$/, ', $1')} UTC`
export const fmtUtcTime = (iso: string | Date) => `${tf.format(new Date(iso))} UTC`

export function ageText(iso: string, now = Date.now()): string {
  const h = (now - new Date(iso).getTime()) / 3_600_000
  if (h < 1) return 'less than an hour ago'
  if (h < 48) return `${Math.round(h)} h ago`
  const d = Math.round(h / 24)
  if (d < 60) return `${d} days ago`
  const mo = d / 30.4
  return mo < 24 ? `${mo.toFixed(0)} months ago` : `${(mo / 12).toFixed(1)} years ago`
}

export const ug = (v: number) => (v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(1))
