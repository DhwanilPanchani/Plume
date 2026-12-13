// Where the dashboard sends API requests, decided at BUILD time.
//
//   Local dev / `vite preview` (default): requests go to the relative path /api/..., and the Vite server's proxy attaches the
//   tenant key (PLUME_API_KEY in frontend/.env.local). The key is never in the browser bundle.
//
//   Hosted build (e.g. Cloudflare Pages): VITE_API_BASE_URL is set, so requests go straight to that URL with
//   "Authorization: Bearer <VITE_DEMO_API_KEY>".
//
// !!! VITE_DEMO_API_KEY IS COMPILED INTO THE PUBLIC JAVASCRIPT BUNDLE: anyone who opens the site can read it. !!!
// It must ONLY ever be the key of the public, read-only, pre-recorded "demo" tenant. NEVER put the default tenant's key, any
// other real tenant's key, or the local PLUME_API_KEY here. vite.config.ts enforces this at build time (build/demoKeyGuard.ts):
// the build fails unless the API itself says the key belongs to a recorded-briefing (demo) tenant.

export interface ApiTarget {
  mode: 'proxy' | 'hosted'
  /** prefix for every API path: "/api" (proxy) or the hosted origin without a trailing slash */
  base: string
  /** headers every API request must carry ({} in proxy mode: the dev server adds the key) */
  headers: Record<string, string>
}

export interface ApiEnv {
  VITE_API_BASE_URL?: string
  VITE_DEMO_API_KEY?: string
}

export function resolveApiTarget(env: ApiEnv): ApiTarget {
  const base = (env.VITE_API_BASE_URL ?? '').trim().replace(/\/+$/, '')
  if (!base) return { mode: 'proxy', base: '/api', headers: {} }
  const key = (env.VITE_DEMO_API_KEY ?? '').trim()
  return { mode: 'hosted', base, headers: key ? { Authorization: `Bearer ${key}` } : {} }
}

export const apiTarget: ApiTarget = resolveApiTarget(import.meta.env)

/** Full URL for an API path such as "/v1/sites". */
export const apiUrl = (path: string): string => `${apiTarget.base}${path}`
