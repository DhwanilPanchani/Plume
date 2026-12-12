// One briefing through the real UI against whatever API the dashboard proxies to; prints outcome + latency, saves a screenshot.
//   node scripts/briefing-check.mjs [baseUrl] ["request text"]
import { chromium } from 'playwright-core'
import { mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const base = process.argv[2] ?? 'http://127.0.0.1:4173'
const text = process.argv[3] ?? 'Which sites are worst in the next 6 hours?'
const out = resolve(dirname(fileURLToPath(import.meta.url)), '../../outputs/demo')
mkdirSync(out, { recursive: true })
const CHROME = process.env.CHROME_PATH ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader'] })
const page = await (await browser.newContext({ viewport: { width: 1440, height: 900 } })).newPage()
let result = null
page.on('response', async (r) => { if (r.url().endsWith('/v1/briefing') && r.request().method() === 'POST') result = await r.json().catch(() => null) })
await page.goto(`${base}/`)
await page.getByRole('listbox').waitFor({ timeout: 30_000 })
await page.getByLabel(/Ask for a briefing/).fill(text)
const t0 = Date.now()
await page.getByRole('button', { name: 'Brief me', exact: true }).click()
// settle on whichever comes first: the composed screen, or a fallback/unavailable notice
const view = page.getByRole('region', { name: 'Briefing', exact: true })
const notice = page.locator('.briefing-state.warn, .briefing-state.off')
await view.or(notice).first().waitFor({ timeout: 460_000 }).catch(() => {})
const rendered = await view.isVisible()
const secs = ((Date.now() - t0) / 1000).toFixed(1)
await page.waitForTimeout(2500)
await page.screenshot({ path: join(out, rendered ? '05-live-briefing.png' : '05-live-briefing-fallback.png') })
console.log(JSON.stringify({ rendered, seconds: Number(secs), status: result?.status, components: result?.layout?.components?.map((c) => c.type) }))
await browser.close()
