import PocketBase from 'pocketbase'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { confirmStepUpWithPasskey, passkeysSupported, signInWithPasskey } from './passkey'

function installWebAuthn(get: () => Promise<unknown>): void {
  vi.stubGlobal('PublicKeyCredential', {
    parseCreationOptionsFromJSON: (value: unknown) => value,
    parseRequestOptionsFromJSON: (value: unknown) => value,
  })
  Object.defineProperty(globalThis.navigator, 'credentials', {
    configurable: true,
    value: { get: vi.fn(get), create: vi.fn() },
  })
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('passkeys', () => {
  it('needs the JSON WebAuthn helpers', () => {
    vi.stubGlobal('PublicKeyCredential', undefined)
    expect(passkeysSupported()).toBe(false)
    installWebAuthn(async () => null)
    expect(passkeysSupported()).toBe(true)
  })

  it('signs in with a passkey and keeps a staff session', async () => {
    installWebAuthn(async () => ({ toJSON: () => ({ id: 'cred' }) }))
    const client = new PocketBase('http://test.local')
    const send = vi.spyOn(client, 'send').mockImplementation(async (path: string) => {
      if (path.endsWith('/request-passkey')) return { sessionId: 's1', options: { publicKey: { challenge: 'c' } } }
      if (path.endsWith('/auth-with-passkey')) return { token: 'passkey-token', record: { id: 'u1', collectionName: 'users' } }
      if (path === '/api/lineledger/me') return { id: 'u1', email: 'a@b.test', name: 'A', locale: 'en', audience: 'staff', companies: [] }
      throw new Error(`unexpected ${path}`)
    })

    const result = await signInWithPasskey(client)

    expect(result.ok).toBe(true)
    expect(client.authStore.token).toBe('passkey-token')
    expect(send.mock.calls.find(([path]) => path.endsWith('/auth-with-passkey'))?.[1]).toMatchObject({
      body: { sessionId: 's1', credential: { id: 'cred' } },
    })
  })

  it('reports a cancelled prompt without signing in', async () => {
    installWebAuthn(async () => {
      throw new DOMException('cancelled', 'NotAllowedError')
    })
    const client = new PocketBase('http://test.local')
    vi.spyOn(client, 'send').mockResolvedValue({ sessionId: 's1', options: { publicKey: {} } })

    const result = await signInWithPasskey(client)

    expect(result.ok).toBe(false)
    expect(!result.ok && result.failure.code).toBe('passkey_cancelled')
    expect(client.authStore.token).toBe('')
  })

  it('confirms a step-up without replacing the current session', async () => {
    installWebAuthn(async () => ({ toJSON: () => ({ id: 'cred' }) }))
    const client = new PocketBase('http://test.local')
    client.authStore.save('current-token', { id: 'u1', collectionName: 'users' } as never)
    const scratchSend = vi.spyOn(PocketBase.prototype, 'send').mockImplementation(async function (this: PocketBase, path: string) {
      if (path.endsWith('/request-passkey')) return { sessionId: 's1', options: { publicKey: {} } }
      if (path.endsWith('/auth-with-passkey')) return { token: 'passkey-token', record: { id: 'u1' } }
      if (path === '/api/lineledger/auth/two-factor/passkey') return null
      throw new Error(`unexpected ${path}`)
    })

    await confirmStepUpWithPasskey(client)

    expect(client.authStore.token).toBe('current-token')
    const confirm = scratchSend.mock.calls.find(([path]) => path === '/api/lineledger/auth/two-factor/passkey')
    expect(confirm?.[1]).toMatchObject({ method: 'POST', body: { token: 'passkey-token' } })
  })
})
