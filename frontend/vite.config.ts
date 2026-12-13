import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'
import { assertDemoKey } from './build/demoKeyGuard'

// The tenant API key lives in frontend/.env.local (gitignored) and is read HERE, in the dev/preview server process.
// The proxy adds the Authorization header, so the key is never part of the browser bundle.
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '') // '' prefix: also non-VITE_ vars, which Vite never exposes to client code
  const target = env.PLUME_API_URL || 'http://127.0.0.1:8090'
  const proxy = {
    '/api': {
      target,
      changeOrigin: true,
      rewrite: (p: string) => p.replace(/^\/api/, ''),
      headers: env.PLUME_API_KEY ? { Authorization: `Bearer ${env.PLUME_API_KEY}` } : {},
      configure: (p: { on: (ev: string, fn: (err: Error, req: unknown, res: any) => void) => void }) => {
        p.on('error', (_err, _req, res) => {
          if (res && !res.headersSent) res.writeHead(502, { 'Content-Type': 'application/json' })
          res?.end?.('{"error":"api_unreachable"}')
        })
      },
    },
  }
  // Hosted build only (VITE_API_BASE_URL set): VITE_DEMO_API_KEY is compiled into the public bundle, so refuse any key the API does
  // not confirm as a demo tenant's. Proxy mode (local dev / preview / demo.sh) is untouched: no VITE_ vars, no key in the bundle.
  const demoKeyGuard = {
    name: 'plume-demo-key-guard',
    apply: 'build' as const,
    async buildStart() {
      const how = await assertDemoKey({ base: env.VITE_API_BASE_URL, key: env.VITE_DEMO_API_KEY, localKey: env.PLUME_API_KEY, skip: env.VITE_SKIP_DEMO_KEY_CHECK === '1' })
      if (how === 'verified') console.log('[plume] VITE_DEMO_API_KEY verified as a demo (recorded-briefing) tenant key; it WILL be public in the bundle')
      if (how === 'skipped') console.warn('[plume] WARNING: demo key check skipped (VITE_SKIP_DEMO_KEY_CHECK=1)')
    },
  }
  return {
    plugins: [react(), demoKeyGuard],
    server: { port: 5173, proxy },
    preview: { port: 4173, proxy },
    build: { chunkSizeWarningLimit: 2500 },
    test: { environment: 'jsdom', globals: true, setupFiles: ['./src/test/setup.ts'], css: false },
  }
})
