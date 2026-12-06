import { clientFor } from '@/auth/clients'

/** Public verification data: published proof manifests only. */
export interface VerificationCheck {
  name: string
  passed: boolean
  detail: string
}

export interface VerificationCheckpoint {
  label: string
  as_of: string
  checks: VerificationCheck[]
  totals: Record<string, number>
}

export interface VerificationSource {
  name: string
  sha256: string
  bytes: number
}

export interface VerificationManifest {
  key: string
  title: string
  company: { id: string; name: string }
  passed: boolean
  audit: { passed: boolean; rows: number; detail: string }
  checkpoints: VerificationCheckpoint[]
  generated_at: string
  zip: string
  source_files: VerificationSource[]
  reports: string[]
}

export interface VerificationApi {
  manifests(): Promise<VerificationManifest[]>
}

export interface VerificationApiOptions {
  fetchImpl?: typeof fetch
  baseUrl?: string
}

export function createVerificationApi(options: VerificationApiOptions = {}): VerificationApi {
  const baseURL = options.baseUrl ?? ''
  return {
    async manifests() {
      const headers = new Headers({ Accept: 'application/json' })
      const token = clientFor('staff').authStore.token
      if (token) headers.set('Authorization', `Bearer ${token}`)
      const fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis)
      const response = await fetchImpl(`${baseURL}/api/lineledger/verification`, { headers })
      if (!response.ok) throw new Error(`verification request failed: ${response.status}`)
      const payload = (await response.json()) as { manifests?: VerificationManifest[] }
      return Array.isArray(payload.manifests) ? payload.manifests : []
    },
  }
}

export const verificationApi: VerificationApi = createVerificationApi()
