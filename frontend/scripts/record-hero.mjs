// Records the README hero clip: radar + wind particles playing over the Aug 2023 smoke, then a site's forecast fan.
//   node scripts/record-hero.mjs <staticBaseUrl> <outDir>      -> <outDir>/frames/*.jpg + fps.txt (assemble with ffmpeg; Playwright's own video needs a separate ffmpeg download)
import { chromium } from 'playwright-core'
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const base = process.argv[2] ?? 'http://127.0.0.1:4180'
const out = process.argv[3] ?? '.'
rmSync(join(out, 'frames'), { recursive: true, force: true })
mkdirSync(join(out, 'frames'), { recursive: true })
const CHROME = process.env.CHROME_PATH ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
const browser = await chromium.launch({ executablePath: CHROME, headless: true, args: ['--use-angle=metal', '--ignore-gpu-blocklist'] })
const ctx = await browser.newContext({ viewport: { width: 1280, height: 760 } })
const page = await ctx.newPage()
let n = 0, t0 = 0
const grab = async (ms) => { const end = Date.now() + ms; while (Date.now() < end) { if (!t0) t0 = Date.now(); await page.screenshot({ path: join(out, 'frames', `${String(n++).padStart(4, '0')}.jpg`), type: 'jpeg', quality: 82 }) } }
await page.goto(`${base}/?lead=6`)
await page.getByRole('listbox').waitFor({ timeout: 60_000 })
await page.getByRole('button', { name: /Smoke radar/ }).click()
const slider = page.getByRole('slider', { name: 'Radar time' })
await slider.waitFor({ timeout: 40_000 })
await slider.focus()
for (let i = 0; i < 12; i++) await page.keyboard.press('ArrowRight') // heaviest-smoke stretch
await page.waitForTimeout(3000) // let frames prefetch
await page.getByRole('button', { name: 'Play radar' }).click()
await grab(9000)
await page.getByRole('button', { name: 'Pause radar' }).click()
await page.getByRole('option').first().click() // forecast fan for the riskiest site
await grab(3500)
writeFileSync(join(out, 'fps.txt'), (n / ((Date.now() - t0) / 1000)).toFixed(2))
await ctx.close()
await browser.close()
