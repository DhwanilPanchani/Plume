// Portfolio capture: drives the running dashboard with Playwright (playwright-core + the Chrome already on this Mac, so no browser
// download) and saves screenshots plus a short scrub/briefing recording to outputs/demo/ (gitignored: it can be large).
//
//   node scripts/capture.mjs [baseUrl]        default http://127.0.0.1:4173 (what scripts/demo.sh serves)
import { chromium } from 'playwright-core'
import { execFileSync, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readdirSync, rmSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const base = process.argv[2] ?? 'http://127.0.0.1:4173'
const out = resolve(dirname(fileURLToPath(import.meta.url)), '../../outputs/demo')
const frames = join(out, '_frames')
const CHROME = process.env.CHROME_PATH ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
if (!existsSync(CHROME)) throw new Error(`Chrome not found at ${CHROME} (set CHROME_PATH)`)
mkdirSync(out, { recursive: true })
rmSync(frames, { recursive: true, force: true })
mkdirSync(frames)

const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--use-gl=angle', '--use-angle=swiftshader', '--enable-unsafe-swiftshader', '--ignore-gpu-blocklist'] })
const page = await (await browser.newContext({ viewport: { width: 1440, height: 900 } })).newPage()
let n = 0
const frame = async () => page.screenshot({ path: join(frames, `f${String(n++).padStart(4, '0')}.png`) })
const shot = async (name) => (await page.screenshot({ path: join(out, name) }), console.log('saved', name))

await page.goto(`${base}/?lead=6`)
await page.getByRole('listbox').waitFor({ timeout: 30_000 })
await page.waitForTimeout(5000) // basemap tiles
await shot('01-overview.png')

await page.getByRole('option').first().click()
await page.getByRole('complementary', { name: /Details for/ }).waitFor()
await page.waitForTimeout(2500)
await shot('02-site-detail-fan-chart.png')

// scrub 6 -> 12 -> 1 -> 3, recording frames while the visuals morph
const slider = page.getByRole('slider')
await slider.focus()
for (const key of ['ArrowRight', 'Home', 'ArrowRight']) {
  await page.keyboard.press(key)
  for (let i = 0; i < 14; i++) (await frame(), await page.waitForTimeout(45))
  await page.waitForTimeout(400)
  await shot(`03-lead-${new URL(page.url()).searchParams.get('lead')}h.png`)
}

// A2UI briefing (works against the local stand-in in demo mode, or the real endpoint when configured)
const box = page.getByLabel(/Ask for a briefing/)
if (await box.isEnabled()) {
  await box.fill('Brief me on tomorrow’s sites')
  await page.getByRole('button', { name: 'Brief me', exact: true }).click()
  const view = page.getByRole('region', { name: 'Briefing' })
  const ok = await view.waitFor({ timeout: 90_000 }).then(() => true, () => false)
  for (let i = 0; i < 16; i++) (await frame(), await page.waitForTimeout(60))
  await page.waitForTimeout(1500)
  await shot(ok ? '04-ai-briefing.png' : '04-briefing-fallback.png')
} else {
  await shot('04-briefing-unavailable.png')
}
await browser.close()

const have = readdirSync(frames).length
if (have && spawnSync('ffmpeg', ['-version']).status === 0) {
  execFileSync('ffmpeg', ['-y', '-loglevel', 'error', '-framerate', '12', '-i', join(frames, 'f%04d.png'), '-vf', 'scale=1280:-2', '-pix_fmt', 'yuv420p', join(out, 'dashboard-demo.mp4')])
  console.log('saved dashboard-demo.mp4')
} else console.log(`ffmpeg not found: ${have} frames left in ${frames}`)
rmSync(frames, { recursive: true, force: true })
console.log('output in', out)
