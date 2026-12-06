import type { EditLocksApi } from './api'
import { useServerEditLock } from './useEditLock'

/**
 * Holds the record's staff edit lease for the length of one action (post,
 * void), the way Laravel's GuardsEditLockedForm does for its forms. When
 * someone else is editing the record the action is skipped and `onBlocked`
 * receives the lease message.
 */
export function useRecordActionLease(options: { locks?: EditLocksApi; onBlocked: (message: string) => void }) {
  const lock = useServerEditLock({ locks: options.locks })

  async function withLease(slug: string, resource: string, recordId: string | undefined, run: () => Promise<void>): Promise<void> {
    if (!recordId) {
      await run()
      return
    }
    const claimed = await lock.begin(slug, resource, recordId)
    if (!claimed) {
      options.onBlocked(lock.message.value || 'Someone else is editing this record. Try again shortly.')
      return
    }
    try {
      await run()
    } finally {
      await lock.release()
    }
  }

  return { lock, withLease }
}
