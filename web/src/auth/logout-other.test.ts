import { describe, expect, it } from 'vitest'
import { logoutOtherDevices } from './session'
import { authRecord, installFetch, testClient, tokenWithExp } from './testing'

describe('logout other devices', () => {
  it('posts the password and keeps the returned token as this device session', async () => {
    const { client } = testClient()
    const current = tokenWithExp(3600)
    const next = tokenWithExp(3600)
    client.authStore.save(current, authRecord())

    const fetchMock = installFetch((call) => {
      expect(call.method).toBe('POST')
      expect(new URL(call.url).pathname).toBe('/api/lineledger/auth/logout-all')
      expect(call.authorization).toBe(current)
      expect(call.body).toEqual({ password: 'CorrectHorse9!' })
      return { status: 200, json: { token: next } }
    })
    try {
      const result = await logoutOtherDevices(client, 'CorrectHorse9!')
      expect(result).toEqual({ ok: true, token: next })
      expect(client.authStore.token).toBe(next)
      expect(client.authStore.record?.id).toBe('user-1')
    } finally {
      fetchMock.restore()
    }
  })

  it('leaves the current token in place when the password is refused', async () => {
    const { client } = testClient()
    const current = tokenWithExp(3600)
    client.authStore.save(current, authRecord())

    const fetchMock = installFetch(() => ({
      status: 422,
      json: {
        message: 'The given data was invalid.',
        errors: { password: ['The provided password is incorrect.'] },
      },
    }))
    try {
      const result = await logoutOtherDevices(client, 'wrong')
      expect(result.ok).toBe(false)
      if (!result.ok) {
        expect(result.failure.status).toBe(422)
        expect(result.failure.code).toBe('validation')
      }
      expect(client.authStore.token).toBe(current)
    } finally {
      fetchMock.restore()
    }
  })
})
