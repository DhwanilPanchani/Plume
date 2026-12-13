// Hosted-mode smoke test: drives a dist/ built with VITE_API_BASE_URL + VITE_DEMO_API_KEY, served by a plain static
// server (NO /api proxy), and checks every API call goes cross-origin to the hosted API and succeeds.
//   node scripts/hosted-check.mjs [staticBaseUrl] [apiOrigin]      (never prints the key)
import { chromium } from 'playwright-core'
import { mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const base = process.argv[2] ?? 'http://127.0.0.1:4180'
const api = process.argv[3] ?? 'https://plume-qibj.onrender.com'
const out = resolve(dirname(fileURLToPath(import.meta.url)), '../../outputs/demo')
mkdirSync(out, { recursive: true })
const CHROME = process.env.CHROME_PATH ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader'] })
const page = await (await browser.newContext({ viewport: { width: 1440, height: 900 } })).newPage()
const calls = [], errors = [], local = []
let briefing = null
page.on('response', async (r) => {
  const u = r.url()
  if (u.startsWith(api)) calls.push({ path: new URL(u).pathname.replace(/\/\d{4}-.*$/, '/<time>'), status: r.status(), auth: !!r.request().headers().authorization })
  else if (u.startsWith(base) && u.includes('/v1/')) local.push(u)
  if (u.endsWith('/v1/briefing') && r.request().method() === 'POST') briefing = await r.json().catch(() => null)
})
page.on('console', (m) => m.type() === 'error' && errors.push(m.text().slice(0, 160)))
page.on('pageerror', (e) => errors.push(String(e).slice(0, 160)))

await page.goto(`${base}/?lead=6`)
await page.getByRole('listbox').waitFor({ timeout: 60_000 })
const siteRows = await page.getByRole('option').count()
await page.getByRole('option').first().click() // forecast + obs detail
await page.getByRole('img', { name: /./ }).first().waitFor({ timeout: 30_000 }).catch(() => {})
await page.waitForTimeout(2500)

await page.getByLabel(/Ask for a briefing/).fill('Which sites are worst in the next 6 hours?')
await page.getByRole('button', { name: 'Brief me', exact: true }).click()
const view = page.getByRole('region', { name: 'Briefing', exact: true })
await view.or(page.locator('.briefing-state.warn, .briefing-state.off')).first().waitFor({ timeout: 60_000 }).catch(() => {})
const briefingRendered = await view.isVisible()
await page.waitForTimeout(1500)

await page.getByRole('button', { name: /Smoke radar/ }).click()
await page.getByRole('slider', { name: 'Radar time' }).waitFor({ timeout: 40_000 }).catch(() => {})
await page.waitForTimeout(4000)
const radarLabel = await page.locator('.radar-time strong').innerText().catch(() => null)
await page.screenshot({ path: join(out, '08-hosted-mode.png') })

const by = (re) => calls.filter((c) => re.test(c.path))
const ok = (xs) => xs.length > 0 && xs.every((c) => c.status === 200)
const report = {
  siteRows,
  sitesOk: ok(by(/\/v1\/sites$/)),
  forecastsOk: ok(by(/\/v1\/forecasts/)),
  observationsOk: ok(by(/\/v1\/observations|\/v1\/sites\/.+\/obs/)),
  briefingRendered, briefingStatus: briefing?.status, briefingRecorded: briefing?.recorded,
  radarManifestOk: ok(by(/\/v1\/raster\/.*times/)), radarFramesOk: ok(by(/\/v1\/raster\/(smoke|wind)\/<time>/)), radarLabel,
  allCallsAuthed: calls.length > 0 && calls.every((c) => c.auth || c.status === 204),
  nonOkCalls: calls.filter((c) => c.status >= 400).length,
  callsToHostedApi: calls.length, callsToStaticOrigin: local.length,
  paths: [...new Set(calls.map((c) => `${c.status} ${c.path}`))],
  errors: errors.slice(0, 5),
}
console.log(JSON.stringify(report, null, 1))
await browser.close()
