import { describe, expect, it } from 'vitest'
import { STAFF_COLLECTION } from './constants'
import {
  confirmStaffEmailChange,
  confirmStaffPasswordReset,
  confirmStaffVerification,
  requestStaffPasswordReset,
} from './lifecycle'
import {
  ensureFragmentCaptured,
  resetFragmentCaptureForTests,
  takeCapturedAuthFragment,
} from './fragment'
import { installFetch, testClient } from './testing'

describe('staff verification, reset, and email change', () => {
  it('strips the fragment before confirm-verification is called', async () => {
    resetFragmentCaptureForTests()
    const location = {
      pathname: '/auth/confirm-verification',
      search: '',
      hash: '#token=verify.token.value',
    }
    ensureFragmentCaptured(location, {
      replaceState() {
        location.hash = ''
      },
    })
    const token = takeCapturedAuthFragment()
    expect(location.hash).toBe('')

    const { client } = testClient()
    const fetchMock = installFetch((call) => {
      expect(location.hash).toBe('')
      expect(call.url.endsWith(`/api/collections/${STAFF_COLLECTION}/confirm-verification`)).toBe(true)
      expect(call.url.includes('token=')).toBe(false)
      expect(call.body).toEqual({ token: 'verify.token.value' })
      return { status: 204 }
    })
    try {
      const result = await confirmStaffVerification(client, token)
      expect(result.ok).toBe(true)
      expect(fetchMock.calls).toHaveLength(1)
    } finally {
      fetchMock.restore()
    }
  })

  it('does not call the API when the fragment token is missing', async () => {
    const { client } = testClient()
    const fetchMock = installFetch(() => ({ status: 204 }))
    try {
      const verification = await confirmStaffVerification(client, '')
      const reset = await confirmStaffPasswordReset(client, '   ', 'CorrectHorse1!', 'CorrectHorse1!')
      const email = await confirmStaffEmailChange(client, '', 'CorrectHorse1!')
      expect(verification.ok).toBe(false)
      expect(reset.ok).toBe(false)
      expect(email.ok).toBe(false)
      expect(fetchMock.calls).toHaveLength(0)
    } finally {
      fetchMock.restore()
    }
  })

  it('confirms password reset and email change on the native collection', async () => {
    const { client } = testClient()
    const fetchMock = installFetch((call) => {
      expect(call.url.includes('/auth-refresh')).toBe(false)
      return { status: 204 }
    })
    try {
      const reset = await confirmStaffPasswordReset(client, 'reset.token', 'CorrectHorse1!', 'CorrectHorse1!')
      const email = await confirmStaffEmailChange(client, 'email.token', 'CorrectHorse1!')
      const requested = await requestStaffPasswordReset(client, 'Ada@Example.Test')
      expect(reset.ok).toBe(true)
      expect(email.ok).toBe(true)
      expect(requested.ok).toBe(true)
      expect(fetchMock.calls.map((call) => call.url.split('/').pop())).toEqual([
        'confirm-password-reset',
        'confirm-email-change',
        'request-password-reset',
      ])
      expect(fetchMock.calls[0]?.body).toEqual({
        token: 'reset.token',
        password: 'CorrectHorse1!',
        passwordConfirm: 'CorrectHorse1!',
      })
      expect(fetchMock.calls[1]?.body).toEqual({ token: 'email.token', password: 'CorrectHorse1!' })
      expect(fetchMock.calls[2]?.body).toEqual({ email: 'ada@example.test' })
    } finally {
      fetchMock.restore()
    }
  })

  it('rejects a weak replacement password before the request', async () => {
    const { client } = testClient()
    const fetchMock = installFetch(() => ({ status: 204 }))
    try {
      const result = await confirmStaffPasswordReset(client, 'reset.token', 'lowercasepassword', 'lowercasepassword')
      expect(result.ok).toBe(false)
      if (!result.ok) {
        expect(result.failure.code).toBe('validation')
      }
      expect(fetchMock.calls).toHaveLength(0)
    } finally {
      fetchMock.restore()
    }
  })
})
