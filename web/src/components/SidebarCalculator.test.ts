// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { en } from '@/i18n/en'
import SidebarCalculator from './SidebarCalculator.vue'

afterEach(() => {
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

async function open(mode: 'standard' | 'adding_machine' = 'standard', target: HTMLInputElement | null = null) {
  const wrapper = mount(SidebarCalculator, {
    props: { open: true, mode, target },
    attachTo: document.body,
    global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en } })] },
  })
  await flushPromises()
  const dialog = wrapper.get('[data-testid="calculator-dialog"]')
  const keys = async (...pressed: string[]) => {
    for (const key of pressed) await dialog.trigger('keydown', { key })
  }
  const display = () => wrapper.get('[data-testid="calculator-display"]').text()
  const tape = () => wrapper.get('[data-testid="calculator-tape"]').text()
  return { wrapper, dialog, keys, display, tape }
}

describe('standard calculator', () => {
  it('computes each operation to the cent', async () => {
    for (const [input, want] of [
      ['8*3=', '24.00'], ['5-2=', '3.00'], ['1-3=', '-2.00'], ['9/2=', '4.50'], ['1/0=', 'Error'],
      ['2+3*4=', '20.00'], ['1..5+1=', '2.50'], ['.5+1=', '1.50'],
    ]) {
      const calc = await open()
      await calc.keys(...input!)
      expect(calc.display(), input).toBe(want)
      calc.wrapper.unmount()
    }
  })

  it('prints the result on the tape and clears it', async () => {
    const calc = await open()
    await calc.keys('8', '*', '3', '=')
    expect(calc.tape()).toMatch(/8\.00×3\.00=24\.00/)
    await calc.keys('c')
    expect(calc.display()).toBe('0')
    expect(calc.tape()).not.toContain('24.00')
  })

  it('erases typed digits but not a result', async () => {
    const calc = await open()
    await calc.keys('1', '2', 'Backspace')
    expect(calc.display()).toBe('1')
    await calc.keys('=', 'Backspace')
    expect(calc.display()).toBe('1.00')
  })

  it('reads a pasted amount', async () => {
    const calc = await open()
    const event = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'clipboardData', { value: { getData: () => '$1,234.50' } })
    calc.dialog.element.dispatchEvent(event)
    await flushPromises()
    expect(calc.display()).toBe('1234.5')
  })

  it('copies the plain result', async () => {
    const writeText = vi.fn(async () => undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    const calc = await open()
    await calc.keys('1', '0', '0', '0', '*', '1', '=')
    expect(calc.display()).toBe('1,000.00')
    await calc.dialog.trigger('keydown', { key: 'c', metaKey: true })
    expect(writeText).toHaveBeenCalledExactlyOnceWith('1000.00')
  })
})

describe('placing the result', () => {
  it('writes the plain amount and tells the form', async () => {
    const input = document.createElement('input')
    document.body.append(input)
    const changed = vi.fn()
    input.addEventListener('change', changed)
    const calc = await open('standard', input)
    await calc.keys('1', '0', '0', '0', '*', '1', '=')
    await calc.dialog.trigger('keydown', { key: 'Enter', metaKey: true })
    expect(input.value).toBe('1000.00')
    expect(changed).toHaveBeenCalledTimes(1)
    expect(calc.wrapper.emitted('close')).toHaveLength(1)
  })

  it('leaves a field alone that cannot be edited or is gone', async () => {
    for (const spoil of [
      (field: HTMLInputElement) => { field.disabled = true },
      (field: HTMLInputElement) => { field.readOnly = true },
      (field: HTMLInputElement) => { field.remove() },
    ]) {
      const input = document.createElement('input')
      document.body.append(input)
      spoil(input)
      const calc = await open('standard', input)
      await calc.keys('5')
      await calc.dialog.trigger('keydown', { key: 'Enter', metaKey: true })
      expect(input.value).toBe('')
      expect(calc.wrapper.emitted('close')).toBeUndefined()
      calc.wrapper.unmount()
    }
  })
})

describe('adding machine', () => {
  it('adds, subtracts and starts again after a total', async () => {
    const calc = await open('adding_machine')
    await calc.keys('7', '+', '2', '-')
    expect(calc.display()).toBe('5.00')
    await calc.keys('=')
    expect(calc.display()).toBe('5.00')
    await calc.keys('=')
    expect(calc.display()).toBe('0.00')
  })

  it('forgets the running total when cleared', async () => {
    const calc = await open('adding_machine')
    await calc.keys('7', '+', 'c', '=')
    expect(calc.display()).toBe('0.00')
  })
})
