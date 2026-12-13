import { describe, expect, it, vi } from 'vitest'
import { resolveApiTarget } from './config'
import { assertDemoKey } from '../../build/demoKeyGuard'

describe('resolveApiTarget (build-time config)', () => {
  it('local dev default: relative /api proxy, no Authorization header, nothing bundled', () => {
    for (const env of [{}, { VITE_API_BASE_URL: '' }, { VITE_API_BASE_URL: '   ' }, { VITE_DEMO_API_KEY: 'ignored-without-a-base-url' }]) {
      expect(resolveApiTarget(env)).toEqual({ mode: 'proxy', base: '/api', headers: {} })
    }
  })

  it('hosted build: reads VITE_API_BASE_URL and VITE_DEMO_API_KEY and sends the key as a Bearer token', () => {
    const t = resolveApiTarget({ VITE_API_BASE_URL: 'https://api.example.test', VITE_DEMO_API_KEY: 'k-123' })
    expect(t).toEqual({ mode: 'hosted', base: 'https://api.example.test', headers: { Authorization: 'Bearer k-123' } })
  })

  it('normalises trailing slashes and whitespace; a missing key means no header rather than "Bearer undefined"', () => {
    expect(resolveApiTarget({ VITE_API_BASE_URL: ' https://api.example.test// ', VITE_DEMO_API_KEY: ' k ' })).toMatchObject({ base: 'https://api.example.test', headers: { Authorization: 'Bearer k' } })
    expect(resolveApiTarget({ VITE_API_BASE_URL: 'https://api.example.test' }).headers).toEqual({})
  })

  it('the module wires import.meta.env at build time (unset under test => proxy mode, so existing tests are unaffected)', async () => {
    const { apiTarget, apiUrl } = await import('./config')
    expect(apiTarget.mode).toBe('proxy')
    expect(apiUrl('/v1/sites')).toBe('/api/v1/sites')
  })
})

describe('demo key guard (the key ends up in public JS, so only a demo tenant key may be bundled)', () => {
  const ok = (body: unknown, status = 200) => vi.fn(async () => new Response(JSON.stringify(body), { status })) as unknown as typeof fetch
  const base = { base: 'https://api.example.test', key: 'demo-key', attempts: 2, delayMs: 1 }

  it('proxy mode never needs a key and never calls the network', async () => {
    const f = vi.fn() as unknown as typeof fetch
    expect(await assertDemoKey({ key: undefined, fetchFn: f })).toBe('not-hosted')
    expect(f).not.toHaveBeenCalled()
  })

  it('accepts a key the API reports as a recorded-briefing (demo) tenant, sending it as a Bearer token to /v1/briefing/status', async () => {
    const f = ok({ recorded: true })
    expect(await assertDemoKey({ ...base, fetchFn: f })).toBe('verified')
    const [url, init] = (f as unknown as ReturnType<typeof vi.fn>).mock.calls[0] as [string, RequestInit]
    expect(url).toBe('https://api.example.test/v1/briefing/status')
    expect((init.headers as Record<string, string>).Authorization).toBe('Bearer demo-key')
  })

  it('REFUSES a real tenant key (no recorded flag), a rejected key, a missing key, and the local dashboard key', async () => {
    await expect(assertDemoKey({ ...base, fetchFn: ok({ recorded: false, used_today: 3 }) })).rejects.toThrow(/does not belong to a demo/)
    await expect(assertDemoKey({ ...base, fetchFn: ok({ enabled: true }) })).rejects.toThrow(/does not belong to a demo/)
    await expect(assertDemoKey({ ...base, fetchFn: ok({ error: 'x' }, 401) })).rejects.toThrow(/rejected/)
    await expect(assertDemoKey({ ...base, key: undefined })).rejects.toThrow(/VITE_DEMO_API_KEY is not/)
    await expect(assertDemoKey({ ...base, localKey: 'demo-key', fetchFn: ok({ recorded: true }) })).rejects.toThrow(/equals PLUME_API_KEY/)
  })

  it('retries while a free-tier host wakes up, then fails with a clear error (not a silent pass)', async () => {
    let n = 0
    const flaky = vi.fn(async () => { if (++n < 2) throw new TypeError('network'); return new Response('{"recorded":true}') }) as unknown as typeof fetch
    expect(await assertDemoKey({ ...base, fetchFn: flaky })).toBe('verified')
    const down = vi.fn(async () => { throw new TypeError('network down') }) as unknown as typeof fetch
    await expect(assertDemoKey({ ...base, fetchFn: down })).rejects.toThrow(/Could not verify.*network down/)
  })

  it('the skip switch bypasses only the network check, never the missing/local-key checks', async () => {
    const f = vi.fn() as unknown as typeof fetch
    expect(await assertDemoKey({ ...base, skip: true, fetchFn: f })).toBe('skipped')
    expect(f).not.toHaveBeenCalled()
    await expect(assertDemoKey({ ...base, skip: true, localKey: 'demo-key' })).rejects.toThrow(/equals PLUME_API_KEY/)
  })
})
