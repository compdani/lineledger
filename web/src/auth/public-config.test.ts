import { afterEach, describe, expect, it, vi } from 'vitest'
import { loadPublicConfig, resetPublicConfigCache } from './public-config'

afterEach(() => {
  resetPublicConfigCache()
})

describe('public config', () => {
  it('is inert when the server does not publish a Turnstile site key', async () => {
    const fetchMock = vi.fn(async () =>
      new Response(JSON.stringify({ turnstile: { enabled: false, site_key: '' } }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    const config = await loadPublicConfig(fetchMock as unknown as typeof fetch)
    expect(config.turnstile).toEqual({ enabled: false, site_key: '' })
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await loadPublicConfig(fetchMock as unknown as typeof fetch)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('publishes the site key only when enabled', async () => {
    const fetchMock = vi.fn(async () =>
      new Response(JSON.stringify({ turnstile: { enabled: true, site_key: 'site-key' } }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    expect((await loadPublicConfig(fetchMock as unknown as typeof fetch)).turnstile).toEqual({
      enabled: true,
      site_key: 'site-key',
    })
  })

  it('treats a network failure or malformed payload as unconfigured', async () => {
    const offline = vi.fn(async () => {
      throw new Error('offline')
    })
    expect((await loadPublicConfig(offline as unknown as typeof fetch)).turnstile.enabled).toBe(false)
    resetPublicConfigCache()
    const malformed = vi.fn(async () => new Response('{}', { status: 200 }))
    expect((await loadPublicConfig(malformed as unknown as typeof fetch)).turnstile.enabled).toBe(false)
  })
})
