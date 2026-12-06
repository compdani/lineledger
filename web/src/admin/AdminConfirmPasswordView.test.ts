// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { en } from '@/i18n/en'
import View from './AdminConfirmPasswordView.vue'

async function open(from: string, confirm: (password: string) => Promise<void>) {
  const page = { template: '<div />' }
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/admin/confirm-password', component: View },
      { path: '/:rest(.*)*', component: page },
    ],
  })
  await router.push({ path: '/admin/confirm-password', query: { from } })
  const wrapper = mount(View, {
    props: { confirm },
    global: { plugins: [router, createI18n({ legacy: false, locale: 'en', messages: { en } })] },
  })
  await wrapper.get('input').setValue('secret')
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  return { wrapper, path: router.currentRoute.value.path }
}

describe('AdminConfirmPasswordView', () => {
  it('confirms the password and returns to the admin page', async () => {
    const confirm = vi.fn(async () => {})
    expect((await open('/admin/users', confirm)).path).toBe('/admin/users')
    expect(confirm).toHaveBeenCalledWith('secret')
  })
  it('returns only to admin pages', async () => {
    expect((await open('//evil.example', async () => {})).path).toBe('/admin')
  })
  it('stays and clears the field when the password is wrong', async () => {
    const { wrapper, path } = await open('/admin', async () => {
      throw new Error('no')
    })
    expect(path).toBe('/admin/confirm-password')
    expect((wrapper.get('input').element as HTMLInputElement).value).toBe('')
    expect(wrapper.get('[role="alert"]').text()).not.toBe('')
  })
})
