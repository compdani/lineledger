import { computed, onBeforeUnmount, ref } from 'vue'
import { editLocks, type EditLocksApi } from './api'

export type EditLockState = 'idle' | 'held' | 'lost' | 'blocked'

export interface ServerEditLockOptions {
  /** Injectable lock client. Defaults to the shared staff client. */
  locks?: EditLocksApi
  /** Heartbeat interval in milliseconds. Defaults to 30 seconds. */
  pollMs?: number
  /** Reports transport failures without clearing the current state. */
  onError?: (err: unknown) => void
}

/** Events that mean the person is still working in the form. */
const ACTIVITY_EVENTS = ['keydown', 'pointerdown', 'input', 'change'] as const

/**
 * Staff edit-lease lifecycle for a single open form.
 *
 * `begin` acquires a lease when the record has a native id and returns false
 * when another staff member holds it. `takeOver` retries with the owner/admin
 * override. Heartbeats renew the lease every 30 seconds while the form is open.
 * A heartbeat only reports activity after a real interaction, so the server's
 * idle window can pause an abandoned tab instead of holding the record
 * forever. `release` is safe to call more than once and on unmount.
 */
export function useServerEditLock(options: ServerEditLockOptions = {}) {
  const locks = options.locks ?? editLocks
  const pollMs = options.pollMs ?? 30_000

  const token = ref('')
  const version = ref('')
  const state = ref<EditLockState>('idle')
  const blocked = ref(false)
  const disabled = ref(false)
  const message = ref('')
  const holderName = ref('')
  const noun = ref('')

  let timer: ReturnType<typeof setInterval> | undefined
  let activity: (() => void) | undefined
  let active = false
  let idlePaused = false
  let lastArgs: { slug: string; resource: string; recordId: string } | null = null

  function stopKeeper(): void {
    if (timer !== undefined) {
      clearInterval(timer)
      timer = undefined
    }
  }

  function onActivity(): void {
    if (!token.value) {
      return
    }
    active = true
    if (idlePaused) {
      void resume()
    }
  }

  function attachActivity(): void {
    if (activity || typeof document === 'undefined') {
      return
    }
    activity = onActivity
    for (const name of ACTIVITY_EVENTS) {
      document.addEventListener(name, activity, true)
    }
  }

  function detachActivity(): void {
    if (!activity || typeof document === 'undefined') {
      return
    }
    for (const name of ACTIVITY_EVENTS) {
      document.removeEventListener(name, activity, true)
    }
    activity = undefined
  }

  function startKeeper(): void {
    stopKeeper()
    if (!token.value) {
      return
    }
    attachActivity()
    timer = setInterval(() => {
      const current = token.value
      if (!current) {
        return
      }
      const reportedActive = active
      active = false
      void locks
        .heartbeat(current, reportedActive)
        .then((beat) => {
          if (token.value !== current) {
            return
          }
          if (beat.version) {
            version.value = beat.version
          }
          if (beat.status === 'held') {
            state.value = 'held'
            blocked.value = false
            idlePaused = false
            return
          }
          if (beat.status === 'idle') {
            // Pause the keeper and let the lease lapse. The next interaction
            // resumes it; the server's idle limit is what protects the record
            // from a forgotten tab.
            stopKeeper()
            idlePaused = true
            state.value = 'idle'
            message.value = 'The edit session is idle. Continue editing to renew it.'
            return
          }
          stopKeeper()
          state.value = 'lost'
          blocked.value = true
          message.value =
            beat.status === 'expired'
              ? 'The edit session expired. Reload the record before saving.'
              : 'Another staff member is now editing this record.'
        })
        .catch((err: unknown) => options.onError?.(err))
    }, pollMs)
  }

  function applyLease(lease: Awaited<ReturnType<EditLocksApi['acquire']>>): boolean {
    noun.value = lease.noun ?? ''
    if (lease.enabled === false) {
      disabled.value = true
      blocked.value = false
      state.value = 'held'
      return true
    }
    disabled.value = false
    if (!lease.acquired || !lease.token || !lease.version) {
      token.value = ''
      version.value = ''
      blocked.value = true
      state.value = 'blocked'
      holderName.value = lease.holder_name ?? ''
      message.value =
        lease.message ??
        (lease.holder_name
          ? `${lease.holder_name} is editing this record.`
          : 'Another staff member is editing this record.')
      return false
    }
    token.value = lease.token
    version.value = lease.version
    blocked.value = false
    state.value = 'held'
    message.value = ''
    holderName.value = ''
    idlePaused = false
    // Opening the form is activity; the first beat should keep it active.
    active = true
    startKeeper()
    return true
  }

  async function begin(
    slug: string,
    resource: string,
    recordId: string,
    takeOver = false,
  ): Promise<boolean> {
    await release()
    if (!recordId) {
      // Records without a native id (legacy or unsaved) stay editable and rely
      // on the optimistic-concurrency check.
      blocked.value = false
      state.value = 'idle'
      return true
    }
    lastArgs = { slug, resource, recordId }
    try {
      const lease = await locks.acquire(slug, resource, recordId, takeOver)
      return applyLease(lease)
    } catch (err) {
      options.onError?.(err)
      blocked.value = true
      state.value = 'blocked'
      message.value = err instanceof Error ? err.message : 'The edit lease could not be acquired.'
      return false
    }
  }

  async function takeOver(slug: string, resource: string, recordId: string): Promise<boolean> {
    return begin(slug, resource, recordId, true)
  }

  /** Resumes a paused lease after the person interacts again. */
  async function resume(): Promise<void> {
    const args = lastArgs
    if (!args) {
      return
    }
    idlePaused = false
    message.value = ''
    try {
      const lease = await locks.acquire(args.slug, args.resource, args.recordId, false)
      if (!applyLease(lease)) {
        options.onError?.(new Error(lease.message ?? 'The edit lease is no longer available.'))
      }
    } catch (err) {
      options.onError?.(err)
      blocked.value = true
      state.value = 'blocked'
      message.value = err instanceof Error ? err.message : 'The edit lease could not be resumed.'
    }
  }

  async function release(): Promise<void> {
    stopKeeper()
    detachActivity()
    const current = token.value
    token.value = ''
    version.value = ''
    blocked.value = false
    state.value = 'idle'
    message.value = ''
    holderName.value = ''
    idlePaused = false
    active = false
    lastArgs = null
    if (current) {
      try {
        await locks.release(current)
      } catch (err) {
        options.onError?.(err)
      }
    }
  }

  onBeforeUnmount(() => {
    void release()
  })

  const credentials = computed(() =>
    token.value && version.value ? { token: token.value, version: version.value } : undefined,
  )

  return { token, version, credentials, state, blocked, disabled, message, holderName, noun, begin, takeOver, release }
}
