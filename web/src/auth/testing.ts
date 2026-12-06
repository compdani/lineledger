import type { Audience } from './constants'
import { createClient } from './clients'
import { MemoryStorage } from './session-store'

export interface CapturedCall {
  url: string
  method: string
  body: unknown
  authorization: string | null
}

export function tokenWithExp(secondsFromNow: number): string {
  const exp = Math.floor(Date.now() / 1000) + secondsFromNow
  return unsignedJwt({ exp, type: 'auth' })
}

export function tokenWithoutExp(): string {
  return unsignedJwt({ type: 'auth' })
}

export function authRecord(collectionName = 'users') {
  return {
    id: 'user-1',
    collectionId: 'pbc_users',
    collectionName,
    email: 'ada@example.test',
  }
}

export function testClient(audience: Audience = 'staff', storage = new MemoryStorage()) {
  return {
    storage,
    client: createClient('http://127.0.0.1:8090', storage, audience),
  }
}

export function installFetch(
  handler: (call: CapturedCall) => { status: number; json?: unknown },
): { calls: CapturedCall[]; restore: () => void } {
  const calls: CapturedCall[] = []
  const previous = globalThis.fetch
  globalThis.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = (init?.method ?? 'GET').toUpperCase()
    let body: unknown
    if (typeof init?.body === 'string' && init.body.length > 0) {
      body = JSON.parse(init.body) as unknown
    }
    const call = { url, method, body, authorization: readHeader(init?.headers, 'authorization') }
    calls.push(call)
    const result = handler(call)
    if (result.status === 204) {
      return new Response(null, { status: 204 })
    }
    return new Response(JSON.stringify(result.json ?? {}), {
      status: result.status,
      headers: { 'content-type': 'application/json' },
    })
  }
  return {
    calls,
    restore() {
      globalThis.fetch = previous
    },
  }
}

function unsignedJwt(payload: Record<string, unknown>): string {
  const encode = (value: object) => btoa(JSON.stringify(value))
  return `${encode({ alg: 'none', typ: 'JWT' })}.${encode(payload)}.sig`
}

function readHeader(headers: HeadersInit | undefined, name: string): string | null {
  if (!headers) {
    return null
  }
  if (headers instanceof Headers) {
    return headers.get(name)
  }
  if (Array.isArray(headers)) {
    const found = headers.find(([key]) => key.toLowerCase() === name)
    return found?.[1] ?? null
  }
  for (const [key, value] of Object.entries(headers)) {
    if (key.toLowerCase() === name) {
      return value
    }
  }
  return null
}
