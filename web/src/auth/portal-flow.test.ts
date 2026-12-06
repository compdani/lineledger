import { describe, expect, it } from 'vitest'
import { CUSTOMER_COLLECTION, EMPLOYEE_COLLECTION } from './constants'
import { completePortalSignIn, requestPortalOtp } from './portal'
import { installFetch, testClient, tokenWithExp, authRecord } from './testing'

describe('portal OTP', () => {
  it('requests and verifies a customer code without an MFA id', async () => {
    const { client } = testClient('customer')
    const fetchMock = installFetch((call) => {
      if (call.url.endsWith(`/api/collections/${CUSTOMER_COLLECTION}/request-otp`)) {
        return { status: 200, json: { otpId: 'otp-customer' } }
      }
      if (call.url.endsWith(`/api/collections/${CUSTOMER_COLLECTION}/auth-with-otp`)) {
        return {
          status: 200,
          json: { token: tokenWithExp(3600), record: authRecord(CUSTOMER_COLLECTION) },
        }
      }
      if (call.url.endsWith('/api/lineledger/me')) {
        return {
          status: 200,
          json: {
            id: 'cust-1',
            email: 'pay@example.test',
            name: 'Pat',
            locale: 'en',
            audience: 'customer',
            companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'customer' }],
          },
        }
      }
      return { status: 500, json: { message: call.url } }
    })

    try {
      const requested = await requestPortalOtp(client, 'customer', 'Pay@Example.Test')
      expect(requested.ok).toBe(true)
      if (!requested.ok) {
        return
      }
      const done = await completePortalSignIn(client, 'customer', requested.challenge, '12345678')
      expect(done.ok).toBe(true)
      const otpCall = fetchMock.calls.find((call) => call.url.includes('/auth-with-otp'))
      expect(otpCall?.body).toEqual({ otpId: 'otp-customer', password: '12345678' })
      expect(JSON.stringify(otpCall?.body)).not.toContain('mfaId')
      expect(fetchMock.calls.some((call) => call.url.includes(EMPLOYEE_COLLECTION))).toBe(false)
      expect(fetchMock.calls.some((call) => call.url.includes('/auth-refresh'))).toBe(false)
    } finally {
      fetchMock.restore()
    }
  })

  it('clears the portal session when /me reports a different audience', async () => {
    const { client } = testClient('employee')
    const fetchMock = installFetch((call) => {
      if (call.url.includes('/request-otp')) {
        return { status: 200, json: { otpId: 'otp-employee' } }
      }
      if (call.url.includes('/auth-with-otp')) {
        return { status: 200, json: { token: tokenWithExp(3600), record: authRecord(EMPLOYEE_COLLECTION) } }
      }
      return {
        status: 200,
        json: {
          id: 'user-1',
          email: 'ada@example.test',
          name: 'Ada',
          locale: 'en',
          audience: 'staff',
          companies: [],
        },
      }
    })
    try {
      const requested = await requestPortalOtp(client, 'employee', 'ada@example.test')
      if (!requested.ok) {
        throw new Error('otp request failed')
      }
      const done = await completePortalSignIn(client, 'employee', requested.challenge, '12345678')
      expect(done.ok).toBe(false)
      if (!done.ok) {
        expect(done.failure.code).toBe('audience_mismatch')
      }
      expect(client.authStore.token).toBe('')
    } finally {
      fetchMock.restore()
    }
  })
})
