import PocketBase, { BaseAuthStore, type RecordModel } from 'pocketbase'
import { STAFF_COLLECTION } from './constants'
import { classifyAuthError } from './errors'
import { fetchMe } from './me'
import type { AuthResult } from './types'

/** One of the signed-in user's registered passkeys. */
export interface Passkey {
  id: string
  name: string
  created: string
  lastUsed: string
}

interface PasskeyOptions {
  sessionId: string
  options: { publicKey: unknown }
}

interface JSONCredentialStatics {
  parseCreationOptionsFromJSON(options: unknown): PublicKeyCredentialCreationOptions
  parseRequestOptionsFromJSON(options: unknown): PublicKeyCredentialRequestOptions
}

interface JSONCredential extends Credential {
  toJSON(): unknown
}

const collectionPath = `/api/collections/${STAFF_COLLECTION}`
const stepUpPath = '/api/lineledger/auth/two-factor/passkey'
const offerDismissedKey = 'juniper.passkeyOfferDismissed'

/** True when this browser can create and use passkeys from JSON options. */
export function passkeysSupported(): boolean {
  const statics = globalThis.PublicKeyCredential as unknown as Partial<JSONCredentialStatics> | undefined
  return Boolean(
    statics &&
      typeof statics.parseCreationOptionsFromJSON === 'function' &&
      typeof statics.parseRequestOptionsFromJSON === 'function' &&
      globalThis.navigator?.credentials,
  )
}

function statics(): JSONCredentialStatics {
  return globalThis.PublicKeyCredential as unknown as JSONCredentialStatics
}

async function assertPasskey(client: PocketBase): Promise<string> {
  const begin = await client.send<PasskeyOptions>(`${collectionPath}/request-passkey`, { method: 'POST' })
  const credential = (await navigator.credentials.get({
    publicKey: statics().parseRequestOptionsFromJSON(begin.options.publicKey),
  })) as JSONCredential | null
  if (!credential) {
    throw new Error('passkey cancelled')
  }
  const auth = await client.send<{ token: string; record: RecordModel }>(`${collectionPath}/auth-with-passkey`, {
    method: 'POST',
    body: { sessionId: begin.sessionId, credential: credential.toJSON() },
  })
  if (!auth.token) {
    throw new Error('passkey sign-in returned no token')
  }
  client.authStore.save(auth.token, auth.record)
  return auth.token
}

/**
 * Signs in with a discoverable passkey. A passkey stands in for both the
 * password and the emailed code.
 */
export async function signInWithPasskey(client: PocketBase): Promise<AuthResult> {
  try {
    await assertPasskey(client)
  } catch (err) {
    client.authStore.clear()
    if (err instanceof DOMException && (err.name === 'NotAllowedError' || err.name === 'AbortError')) {
      return { ok: false, failure: { code: 'passkey_cancelled', status: 0, message: '' }, restart: false }
    }
    const failure = classifyAuthError(err)
    return {
      ok: false,
      failure: failure.code === 'unexpected' || failure.code === 'validation' ? { ...failure, code: 'passkey_failed' } : failure,
      restart: false,
    }
  }
  try {
    const me = await fetchMe(client)
    if (me.audience !== 'staff') {
      client.authStore.clear()
      return { ok: false, failure: { code: 'audience_mismatch', status: 403, message: '' }, restart: false }
    }
    return { ok: true, me }
  } catch (err) {
    client.authStore.clear()
    return { ok: false, failure: classifyAuthError(err), restart: false }
  }
}

/** Registers a passkey for the signed-in staff user. */
export async function registerPasskey(client: PocketBase, name: string): Promise<void> {
  const begin = await client.send<PasskeyOptions>(`${collectionPath}/request-passkey-registration`, { method: 'POST' })
  const credential = (await navigator.credentials.create({
    publicKey: statics().parseCreationOptionsFromJSON(begin.options.publicKey),
  })) as JSONCredential | null
  if (!credential) {
    throw new Error('passkey cancelled')
  }
  await client.send(`${collectionPath}/confirm-passkey-registration`, {
    method: 'POST',
    body: { sessionId: begin.sessionId, name: name.trim(), credential: credential.toJSON() },
  })
}

export async function listPasskeys(client: PocketBase): Promise<Passkey[]> {
  const rows = await client.collection('_passkeys').getFullList({ sort: '-created', requestKey: null })
  return rows.map((row) => ({
    id: row.id,
    name: String(row.name ?? ''),
    created: String(row.created ?? ''),
    lastUsed: String(row.lastUsed ?? ''),
  }))
}

export async function deletePasskey(client: PocketBase, id: string): Promise<void> {
  await client.collection('_passkeys').delete(id)
}

/**
 * Confirms the sensitive-settings step-up with a passkey. The passkey signs in
 * on a throwaway client; the server checks it is the same person, counts it
 * for this session and signs the throwaway session out.
 */
export async function confirmStepUpWithPasskey(client: PocketBase): Promise<void> {
  const scratch = new PocketBase(client.baseURL, new BaseAuthStore())
  const passkeyToken = await assertPasskey(scratch)
  await client.send(stepUpPath, {
    method: 'POST',
    body: { token: passkeyToken },
  })
}

/** A short default name for a new passkey, from the browser's platform. */
export function defaultPasskeyName(): string {
  const nav = globalThis.navigator as (Navigator & { userAgentData?: { platform?: string } }) | undefined
  const platform = nav?.userAgentData?.platform || nav?.platform || ''
  return platform ? `${platform} passkey` : 'Passkey'
}

export function passkeyOfferDismissed(userId: string): boolean {
  try {
    return localStorage.getItem(`${offerDismissedKey}.${userId}`) === '1'
  } catch {
    return false
  }
}

export function dismissPasskeyOffer(userId: string): void {
  try {
    localStorage.setItem(`${offerDismissedKey}.${userId}`, '1')
  } catch {
    // Private windows may refuse storage; the offer then shows again.
  }
}
