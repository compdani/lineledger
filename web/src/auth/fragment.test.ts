import { describe, expect, it } from 'vitest'
import {
  ensureFragmentCaptured,
  readHashToken,
  resetFragmentCaptureForTests,
  takeCapturedAuthFragment,
  takeFragmentToken,
} from './fragment'

describe('auth fragments', () => {
  it('reads a fragment token and strips it before a later call can see it', () => {
    const location = {
      pathname: '/auth/confirm-verification',
      search: '',
      hash: '#token=header.payload.sig',
    }
    const events: string[] = []
    const token = takeFragmentToken(location, {
      replaceState(_data, _unused, url) {
        events.push(String(url))
        location.hash = ''
      },
    })

    expect(token).toBe('header.payload.sig')
    expect(location.hash).toBe('')
    expect(events).toEqual(['/auth/confirm-verification'])
    expect(location.search).toBe('')
  })

  it('preserves plus signs and ignores a query-string token', () => {
    expect(readHashToken('#token=abc+def%2Fxyz')).toBe('abc+def/xyz')
    expect(readHashToken('')).toBe('')
    const location = {
      pathname: '/auth/confirm-password-reset',
      search: '?token=from-query',
      hash: '#token=from-fragment',
    }
    const token = takeFragmentToken(location, {
      replaceState() {
        location.hash = ''
      },
    })
    expect(token).toBe('from-fragment')
    expect(location.search).toBe('?token=from-query')
  })

  it('captures once and the continuation reads the token only after the fragment is gone', () => {
    resetFragmentCaptureForTests()
    const location = {
      pathname: '/auth/confirm-email-change',
      search: '',
      hash: '#token=email.change.token',
    }
    let hashAtRead = 'not-yet'
    ensureFragmentCaptured(location, {
      replaceState() {
        location.hash = ''
      },
    })
    expect(location.hash).toBe('')
    const token = takeCapturedAuthFragment()
    hashAtRead = location.hash
    expect(token).toBe('email.change.token')
    expect(hashAtRead).toBe('')
    expect(takeCapturedAuthFragment()).toBe('')
  })
})
