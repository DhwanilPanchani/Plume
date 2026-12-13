// Build-time guard for the hosted (public-bundle) mode. The key passed as VITE_DEMO_API_KEY ends up readable by every visitor,
// so the build refuses to proceed unless the API confirms it belongs to a demo tenant: only tenants served the fixed
// pre-recorded briefing report `recorded: true` from /v1/briefing/status. A real tenant's key (e.g. the default tenant)
// does not, and also cannot be the local PLUME_API_KEY.

export interface GuardInput {
  base?: string
  key?: string
  localKey?: string // PLUME_API_KEY from .env.local, if any
  skip?: boolean // VITE_SKIP_DEMO_KEY_CHECK=1: offline builds only
  fetchFn?: typeof fetch
  attempts?: number
  delayMs?: number
}

export async function assertDemoKey({ base, key, localKey, skip, fetchFn = fetch, attempts = 4, delayMs = 15_000 }: GuardInput): Promise<'not-hosted' | 'skipped' | 'verified'> {
  const origin = (base ?? '').trim().replace(/\/+$/, '')
  if (!origin) return 'not-hosted' // proxy mode: the key never enters the bundle
  if (!key) throw new Error('VITE_API_BASE_URL is set but VITE_DEMO_API_KEY is not: the hosted build needs the demo tenant key.')
  if (localKey && key === localKey) throw new Error('VITE_DEMO_API_KEY equals PLUME_API_KEY (the local dashboard key). Refusing to bundle a real tenant key into public JavaScript.')
  if (skip) return 'skipped'
  let last = ''
  for (let i = 0; i < attempts; i++) {
    try {
      const res = await fetchFn(`${origin}/v1/briefing/status`, { headers: { Authorization: `Bearer ${key}` } })
      if (res.status === 401) throw new GuardError('VITE_DEMO_API_KEY was rejected by the API (401).')
      if (res.ok) {
        const body = (await res.json()) as { recorded?: boolean }
        if (body.recorded === true) return 'verified'
        throw new GuardError('VITE_DEMO_API_KEY does not belong to a demo (recorded-briefing) tenant. Refusing to bundle it into public JavaScript.')
      }
      last = `HTTP ${res.status}`
    } catch (e) {
      if (e instanceof GuardError) throw e
      last = e instanceof Error ? e.message : String(e)
    }
    if (i < attempts - 1) await new Promise((r) => setTimeout(r, delayMs)) // a free-tier host may be waking up
  }
  throw new Error(`Could not verify VITE_DEMO_API_KEY against ${origin} (${last}). Set VITE_SKIP_DEMO_KEY_CHECK=1 only for an offline build.`)
}

class GuardError extends Error {}
