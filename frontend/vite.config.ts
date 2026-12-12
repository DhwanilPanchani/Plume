import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'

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
  return {
    plugins: [react()],
    server: { port: 5173, proxy },
    preview: { port: 4173, proxy },
    build: { chunkSizeWarningLimit: 2500 },
    test: { environment: 'jsdom', globals: true, setupFiles: ['./src/test/setup.ts'], css: false },
  }
})
