// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { EditLocksApi } from './api'
import { useServerEditLock } from './useEditLock'

function fakeLocks(overrides: Partial<EditLocksApi> = {}): EditLocksApi {
  return {
    acquire: vi.fn(async () => ({
      acquired: true,
      token: 't'.repeat(40),
      version: 'v1',
      noun: 'account',
    })),
    heartbeat: vi.fn(async () => ({ status: 'held', version: 'v2' })),
    release: vi.fn(async () => undefined),
    ...overrides,
  }
}

function mountLock(locks: EditLocksApi, pollMs = 1000) {
  let lock!: ReturnType<typeof useServerEditLock>
  const wrapper = mount(
    defineComponent({
      setup() {
        lock = useServerEditLock({ locks, pollMs })
        return () => h('div')
      },
    }),
  )
  return { lock, wrapper }
}

afterEach(() => {
  vi.useRealTimers()
})

describe('useServerEditLock', () => {
  it('acquires a lease and sends the version back on heartbeat', async () => {
    vi.useFakeTimers()
    const locks = fakeLocks()
    const { lock } = mountLock(locks)

    expect(await lock.begin('acme', 'accounts', 'rec-1')).toBe(true)
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'accounts', 'rec-1', false)
    expect(lock.token.value).toBe('t'.repeat(40))
    expect(lock.version.value).toBe('v1')
    expect(lock.state.value).toBe('held')

    await vi.advanceTimersByTimeAsync(1000)
    expect(locks.heartbeat).toHaveBeenCalledWith('t'.repeat(40), true)
    expect(lock.version.value).toBe('v2')
  })

  it('blocks the form when another member holds the lease', async () => {
    vi.useFakeTimers()
    const locks = fakeLocks({
      acquire: vi.fn(async () => ({
        acquired: false,
        noun: 'account',
        holder_name: 'Quinlan Holder',
        message: 'Quinlan Holder is editing this account.',
      })),
    })
    const { lock } = mountLock(locks)

    expect(await lock.begin('acme', 'accounts', 'rec-1')).toBe(false)
    expect(lock.blocked.value).toBe(true)
    expect(lock.state.value).toBe('blocked')
    expect(lock.message.value).toContain('Quinlan Holder')

    await vi.advanceTimersByTimeAsync(5000)
    expect(locks.heartbeat).not.toHaveBeenCalled()
  })

  it('keeps records without a native id editable without a lease', async () => {
    const locks = fakeLocks()
    const { lock } = mountLock(locks)

    expect(await lock.begin('acme', 'accounts', '')).toBe(true)
    expect(locks.acquire).not.toHaveBeenCalled()
    expect(lock.state.value).toBe('idle')
  })

  it('marks the lease lost when the heartbeat is replaced', async () => {
    vi.useFakeTimers()
    const locks = fakeLocks({
      heartbeat: vi.fn(async () => ({ status: 'lost' })),
    })
    const { lock } = mountLock(locks)
    await lock.begin('acme', 'accounts', 'rec-1')

    await vi.advanceTimersByTimeAsync(1000)

    expect(lock.state.value).toBe('lost')
    expect(lock.blocked.value).toBe(true)
  })

  it('pauses an idle lease and resumes it on the next interaction', async () => {
    vi.useFakeTimers()
    const locks = fakeLocks({
      heartbeat: vi.fn(async () => ({ status: 'idle' })),
    })
    const { lock } = mountLock(locks)
    await lock.begin('acme', 'accounts', 'rec-1')

    await vi.advanceTimersByTimeAsync(1000)
    expect(lock.state.value).toBe('idle')

    await vi.advanceTimersByTimeAsync(5000)
    expect(locks.heartbeat).toHaveBeenCalledTimes(1)

    vi.mocked(locks.heartbeat).mockResolvedValue({ status: 'held', version: 'v3' })
    document.dispatchEvent(new KeyboardEvent('keydown'))
    await flushPromises()

    expect(locks.acquire).toHaveBeenCalledTimes(2)
    expect(lock.state.value).toBe('held')
    expect(lock.version.value).toBe('v1')
  })

  it('releases on unmount and a second release is a no-op', async () => {
    const locks = fakeLocks()
    const { lock, wrapper } = mountLock(locks)
    await lock.begin('acme', 'accounts', 'rec-1')
    const token = lock.token.value

    wrapper.unmount()
    expect(locks.release).toHaveBeenCalledWith(token)

    await lock.release()
    expect(locks.release).toHaveBeenCalledTimes(1)
    expect(lock.token.value).toBe('')
  })

  it('takes over with the owner/admin override', async () => {
    const locks = fakeLocks()
    const { lock } = mountLock(locks)

    expect(await lock.takeOver('acme', 'accounts', 'rec-1')).toBe(true)
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'accounts', 'rec-1', true)
  })
})
