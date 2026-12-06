import { describe, expect, it } from 'vitest'
import { createExpenseEditLocks } from '@/expenses/editLock'

describe('expense edit locks', () => {
  it('acquires, heartbeats, and releases without putting the token in the query', async () => {
    const calls: Array<{ url: string; init?: RequestInit }> = []
    const locks = createExpenseEditLocks({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        if (String(input).endsWith('/release')) {
          return new Response(null, { status: 204 })
        }
        if (String(input).endsWith('/heartbeat')) {
          return Response.json({ status: 'held', version: 'v'.repeat(20) })
        }
        return Response.json({
          acquired: false,
          noun: 'expense',
          message: 'Quinn is editing this expense. Try again when they are done.',
          holder: { name: 'Quinn', expires_at_ms: 10 },
        })
      },
    })

    const denied = await locks.acquire('juniper co', 'rec-1')
    expect(denied.acquired).toBe(false)
    expect(denied.holder_name).toBe('Quinn')
    expect(denied.message).toContain('Quinn')
    const held = createExpenseEditLocks({
      token: () => 'staff-token',
      fetchImpl: async (input, init) => {
        calls.push({ url: String(input), init })
        return Response.json({ acquired: true, token: 't'.repeat(40), version: 'v'.repeat(20), changed_at_ms: 5 })
      },
    })
    const lease = await held.acquire('acme', 'rec-9', true)
    expect(lease).toEqual({
      acquired: true,
      token: 't'.repeat(40),
      version: 'v'.repeat(20),
      changed_at_ms: 5,
    })
    const beat = await locks.heartbeat('t'.repeat(40), true)
    expect(beat.status).toBe('held')
    await locks.release('t'.repeat(40))

    const acquire = new URL(calls[0].url, 'http://local')
    expect(acquire.pathname).toBe('/api/lineledger/companies/juniper%20co/edit-locks')
    expect(JSON.parse(String(calls[0].init?.body))).toEqual({
      resource: 'expenses',
      record_id: 'rec-1',
      take_over: false,
    })
    expect(new Headers(calls[0].init?.headers).get('Authorization')).toBe('Bearer staff-token')
    expect(JSON.parse(String(calls[1].init?.body))).toMatchObject({ resource: 'expenses', take_over: true })
    expect(String(calls[2].url)).toContain('/edit-locks/heartbeat')
    expect(String(calls[3].url)).toContain('/edit-locks/release')
  })
})
