// Drives the smoke/wind radar in the real dashboard: lazy loading, playback crossfade, frame rate, reduced motion, screenshots.
//   node scripts/radar-check.mjs [baseUrl]
import { chromium } from 'playwright-core'
import { mkdirSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const base = process.argv[2] ?? 'http://127.0.0.1:4173'
const out = resolve(dirname(fileURLToPath(import.meta.url)), '../../outputs/demo')
mkdirSync(out, { recursive: true })
const CHROME = process.env.CHROME_PATH ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: process.env.SOFTWARE_GL ? ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader'] : ['--use-angle=metal', '--ignore-gpu-blocklist'] }) // real GPU by default; SOFTWARE_GL=1 forces swiftshader
const report = {}

async function session(name, reducedMotion) {
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, reducedMotion: reducedMotion ? 'reduce' : 'no-preference' })
  const page = await ctx.newPage()
  const errors = [], reqs = []
  page.on('console', (m) => m.type() === 'error' && errors.push(m.text().slice(0, 160)))
  page.on('pageerror', (e) => errors.push(String(e).slice(0, 160)))
  page.on('request', (r) => r.url().includes('/v1/raster/') && reqs.push(r.url().split('/v1/raster/')[1]))
  await page.goto(`${base}/?lead=6`)
  await page.getByRole('listbox').waitFor({ timeout: 30_000 })
  const before = reqs.length
  await page.getByRole('button', { name: /Smoke radar/ }).click()
  await page.getByRole('slider', { name: 'Radar time' }).waitFor({ timeout: 20_000 })
  await page.waitForTimeout(3000)
  const afterEnable = reqs.length
  // jump to the heaviest-smoke day, exact frame
  const slider = page.getByRole('slider', { name: 'Radar time' })
  await slider.focus()
  for (let i = 0; i < 12; i++) await page.keyboard.press('ArrowRight')
  await page.waitForTimeout(2500)
  const label = await page.locator('.radar-time strong').innerText()
  await page.screenshot({ path: join(out, reducedMotion ? '06-radar-reduced-motion.png' : '06-radar-smoke-wind.png') })
  const r = { requestsBeforeEnable: before, requestsAfterEnable: afterEnable, label }
  if (!reducedMotion) {
    // frame rate of the page while particles animate
    r.fps = await page.evaluate(() => new Promise((res) => { let n = 0; const t0 = performance.now(); const f = (t) => { n++; t - t0 < 3000 ? requestAnimationFrame(f) : res(+(n / ((t - t0) / 1000)).toFixed(1)) }; requestAnimationFrame(f) }))
    // playback: crossfade between real frames, lazy prefetch
    await page.getByRole('button', { name: 'Play radar' }).click()
    const labels = new Set(), fades = new Set()
    for (let i = 0; i < 30; i++) { await page.waitForTimeout(250); labels.add(await page.locator('.radar-time strong').innerText()); const sub = await page.locator('.radar-time .muted').innerText(); if (/fading/.test(sub)) fades.add(sub) }
    await page.screenshot({ path: join(out, '07-radar-playing.png') })
    await page.getByRole('button', { name: 'Pause radar' }).click()
    r.playbackFramesSeen = labels.size
    r.sawCrossfadeLabel = fades.size > 0
    r.requestsAfterPlayback = reqs.length
    r.distinctFramesRequested = new Set(reqs.filter((u) => u.startsWith('smoke/') && !u.endsWith('times'))).size
  } else {
    r.playDisabled = await page.getByRole('button', { name: 'Play radar' }).isDisabled()
  }
  r.errors = errors.slice(0, 5)
  await ctx.close()
  report[name] = r
}
await session('normal', false)
await session('reducedMotion', true)
await browser.close()
console.log(JSON.stringify(report, null, 1))
