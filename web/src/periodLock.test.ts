import { expect, it, vi } from 'vitest'
import { periodLockPrompt, withPeriodLock } from './periodLock'

const url = '/api/lineledger/companies/acme/bills/1/actions/post'

function server() {
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input).endsWith('/period-override')) {
      return JSON.parse(String(init?.body)).password === 'right'
        ? new Response(JSON.stringify({ token: 'T' }), { status: 200 })
        : new Response(JSON.stringify({ errors: { password: ['Wrong.'] } }), { status: 422 })
    }
    return new Headers(init?.headers).get('X-Period-Override') === 'T'
      ? new Response('{}', { status: 200 })
      : new Response('{}', { status: 423, headers: { 'X-Period-Locked': 'block' } })
  })
}

it('asks for the password and repeats the same request', async () => {
  const next = server()
  const pending = withPeriodLock(next as typeof fetch)(url, { method: 'POST', body: '{"a":1}', headers: { Authorization: 'Bearer x' } })
  await vi.waitFor(() => expect(periodLockPrompt.value?.mode).toBe('block'))
  expect(await periodLockPrompt.value?.confirm('wrong')).toBe('Wrong.')
  expect(await periodLockPrompt.value?.confirm('right')).toBe('')
  expect((await pending).status).toBe(200)
  const last = next.mock.calls.at(-1)
  expect(last?.[0]).toBe(url)
  expect(last?.[1]?.body).toBe('{"a":1}')
  expect(new Headers(last?.[1]?.headers).get('Authorization')).toBe('Bearer x')
})

it('returns the refusal when the user cancels', async () => {
  const pending = withPeriodLock(server() as typeof fetch)(url, { method: 'POST' })
  await vi.waitFor(() => expect(periodLockPrompt.value).not.toBeNull())
  periodLockPrompt.value?.cancel()
  expect((await pending).status).toBe(423)
  expect(periodLockPrompt.value).toBeNull()
})
