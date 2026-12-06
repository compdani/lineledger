import { ref } from 'vue'

export interface PeriodLockPrompt {
  mode: 'block' | 'warn'
  company: string
  confirm: (password: string) => Promise<string>
  cancel: () => void
}

/** The open closed-period question, shown by PeriodLockDialog. */
export const periodLockPrompt = ref<PeriodLockPrompt | null>(null)

const companyPath = /\/api\/lineledger\/companies\/([^/]+)\//

/**
 * Wraps fetch so every form that meets the lock date asks once and, when the
 * user confirms, repeats the same request with the one-use override.
 */
export function withPeriodLock(next: typeof fetch): typeof fetch {
  return async (input, init) => {
    const response = await next(input, init)
    const mode = response.headers?.get?.('X-Period-Locked')
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    const company = companyPath.exec(url)?.[1]
    if (response.ok || (mode !== 'block' && mode !== 'warn') || !company || typeof input === 'object' && 'url' in input) {
      return response
    }
    const token = await ask(next, url, company, mode, init)
    if (!token) return response
    const headers = new Headers(init?.headers)
    headers.set('X-Period-Override', token)
    return next(input, { ...init, headers })
  }
}

function ask(next: typeof fetch, url: string, company: string, mode: 'block' | 'warn', init?: RequestInit): Promise<string> {
  return new Promise((resolve) => {
    const done = (token: string) => {
      periodLockPrompt.value = null
      resolve(token)
    }
    periodLockPrompt.value = {
      mode,
      company,
      cancel: () => done(''),
      async confirm(password) {
        const headers = new Headers({ 'Content-Type': 'application/json' })
        const authorization = new Headers(init?.headers).get('Authorization')
        if (authorization) headers.set('Authorization', authorization)
        const base = url.slice(0, url.indexOf('/api/lineledger/'))
        const response = await next(`${base}/api/lineledger/companies/${company}/period-override`, {
          method: 'POST',
          headers,
          credentials: init?.credentials,
          body: JSON.stringify({ password }),
        })
        const data = (await response.json().catch(() => ({}))) as { token?: string; message?: string; errors?: { password?: string[] } }
        if (response.ok && data.token) {
          done(data.token)
          return ''
        }
        return data.errors?.password?.[0] ?? data.message ?? 'Try again.'
      },
    }
  })
}
