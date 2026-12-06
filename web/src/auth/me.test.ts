import { describe, expect, it } from 'vitest'
import { passwordMeetsPolicy } from './constants'
import { MeContractError, parseMe, portalDecision, staffDestination } from './me'
import type { Me } from './types'

const me: Me = {
  id: 'user-1',
  email: 'ada@example.test',
  name: 'Ada',
  locale: 'en',
  audience: 'staff',
  companies: [
    { id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' },
    { id: 'c2', slug: 'beta-co', name: 'Beta', role: 'accountant' },
  ],
}

describe('GET /api/lineledger/me', () => {
  it('accepts the staff, customer, and employee contract', () => {
    expect(parseMe(me)).toEqual(me)
    expect(parseMe({ ...me, audience: 'customer', companies: [me.companies[0]] }).audience).toBe('customer')
    expect(parseMe({ ...me, audience: 'employee', companies: [] }).companies).toEqual([])
  })

  it('accepts the same-origin legal notices returned by /me', () => {
    const pending = {
      ...me,
      outstandingLegal: [
        { key: 'terms' as const, version: '2026-11-26', url: '/terms.html' },
        { key: 'privacy' as const, version: '2026-11-26', url: '/privacy.html' },
      ],
    }
    expect(parseMe(pending).outstandingLegal).toEqual(pending.outstandingLegal)
    expect(parseMe({
      ...me,
      outstandingLegal: [{ key: 'terms', version: '2026-07-28', url: 'https://lineledger.ca/terms' }],
    }).outstandingLegal?.[0]?.url).toBe('https://lineledger.ca/terms')
    expect(() => parseMe({
      ...me,
      outstandingLegal: [{ key: 'terms', version: '2026-11-26', url: 'http://example.test/terms.html' }],
    })).toThrow(MeContractError)
    expect(() => parseMe({
      ...me,
      outstandingLegal: [{ key: 'terms', version: '2026-11-26', url: '//example.test/terms.html' }],
    })).toThrow(MeContractError)
  })

  it('rejects a drifted payload', () => {
    expect(() => parseMe({ ...me, audience: 'superuser' })).toThrow(MeContractError)
    expect(() => parseMe({ ...me, companies: [{ id: 'c1', slug: 'Bad Slug', name: 'Acme', role: 'owner' }] })).toThrow(MeContractError)
    expect(() => parseMe({ id: 'user-1' })).toThrow(MeContractError)
  })

  it('sends the remembered company to its dashboard, several to the picker, and none to setup', () => {
    expect(staffDestination(me)).toBe('/companies')
    expect(staffDestination({ ...me, companies: [me.companies[0]!] })).toBe('/acme/dashboard')
    expect(staffDestination({ ...me, companies: [] })).toBe('/welcome')
    expect(staffDestination({ ...me, current_company: 'beta-co' })).toBe('/beta-co/dashboard')
    expect(staffDestination({ ...me, current_company: 'missing' })).toBe('/companies')
  })

  it('requires an explicit portal switch', () => {
    const customer = { ...me, audience: 'customer' as const }
    expect(portalDecision(customer, 'acme', null)).toBe('enter')
    expect(portalDecision(customer, 'acme', 'acme')).toBe('enter')
    expect(portalDecision(customer, 'beta-co', 'acme')).toBe('switch')
    expect(portalDecision(customer, 'missing', 'acme')).toBe('denied')
  })
})

describe('password policy', () => {
  it('matches the staff complexity rule', () => {
    expect(passwordMeetsPolicy('lowercasepassword')).toBe(false)
    expect(passwordMeetsPolicy('CorrectHorse1!')).toBe(true)
  })
})
