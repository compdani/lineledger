// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { StaffRegistrationResult } from '@/auth/registration'
import { en } from '@/i18n/en'
import RegisterView from './RegisterView.vue'

async function mountView(register: () => Promise<StaffRegistrationResult>) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/register', name: 'staff-register', component: RegisterView },
      { path: '/login', name: 'staff-login', component: { template: '<div />' } },
    ],
  })
  await router.push('/register')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(RegisterView, {
    props: { register: register as never },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

async function fill(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper']) {
  await wrapper.get('[data-testid="registration-name"]').setValue('New Hire')
  await wrapper.get('[data-testid="registration-email"]').setValue('new@example.test')
  await wrapper.get('[data-testid="registration-password"]').setValue('CorrectHorseBattery9!')
  await wrapper.get('[data-testid="registration-password-confirm"]').setValue('CorrectHorseBattery9!')
  await wrapper.get('[data-testid="registration-terms"]').setValue(true)
  await wrapper.get('[data-testid="registration-form"]').trigger('submit')
  await flushPromises()
}

describe('RegisterView', () => {
  it('registers a staff account and asks the user to verify the address', async () => {
    const register = vi.fn(async () => ({ ok: true }) as StaffRegistrationResult)
    const { wrapper } = await mountView(register)

    await fill(wrapper)

    expect(register).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({
        name: 'New Hire',
        email: 'new@example.test',
        terms: true,
      }),
    )
    expect(wrapper.get('[data-testid="registration-done"]').text()).toContain('Check your email')
  })

  it('shows closed registration and field errors', async () => {
    const closed = vi.fn(async () => ({
      ok: false,
      failure: { code: 'forbidden', status: 403, message: '' },
      fields: {},
    }) as StaffRegistrationResult)
    const first = await mountView(closed)
    await fill(first.wrapper)
    expect(first.wrapper.text()).toContain('Registration is currently closed.')

    const invalid = vi.fn(async () => ({
      ok: false,
      failure: { code: 'validation', status: 400, message: '' },
      fields: { email: 'The email is invalid.' },
    }) as StaffRegistrationResult)
    const second = await mountView(invalid)
    await fill(second.wrapper)
    expect(second.wrapper.text()).toContain('The email is invalid.')
  })
})
