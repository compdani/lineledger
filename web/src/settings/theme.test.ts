// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { applyTheme, saveTheme, storedTheme, watchSystemTheme, type Theme } from './theme'

afterEach(() => {
  localStorage.clear()
  vi.unstubAllGlobals()
})

describe('Tidewater appearance', () => {
  it('persists the preference and applies the browser theme as a data attribute', () => {
    const root = document.createElement('div')
    saveTheme('dark')
    expect(storedTheme()).toBe('dark')
    applyTheme(storedTheme(), root, false)
    expect(root.dataset.theme).toBe('dark')
    saveTheme('light')
    applyTheme(storedTheme(), root, true)
    expect(root.dataset.theme).toBe('light')
    saveTheme('system')
    applyTheme(storedTheme(), root, true)
    expect(root.dataset.theme).toBe('dark')
  })

  it('tracks media changes in system mode, ignores them in light mode, and unsubscribes', () => {
    const media = new EventTarget()
    const changed = vi.fn()
    let setting: Theme = 'system'
    vi.stubGlobal('matchMedia', () => media)
    const stop = watchSystemTheme(() => setting, changed)
    const emit = (matches: boolean) => media.dispatchEvent(Object.assign(new Event('change'), { matches }))
    emit(true)
    emit(false)
    setting = 'light'
    emit(true)
    stop()
    setting = 'system'
    emit(true)
    expect(changed.mock.calls).toEqual([['dark'], ['light']])
  })
})
