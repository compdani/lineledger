// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clientFor } from '@/auth/clients'
import { InvitationApiError, type InvitationApi, type InvitationPreview } from '@/companies/invitation'
import { en } from '@/i18n/en'
import InvitationAcceptView from './InvitationAcceptView.vue'

afterEach(() => {
  clientFor('staff').authStore.clear()
  vi.clearAllMocks()
})

const preview: InvitationPreview = {
  id: 'inv-1',
  company_id: 'co-1',
  company_name: 'Cedar Ridge Trading',
  company_slug: 'cedar-ridge-trading',
  email: 'new@example.test',
  role: 'accountant',
  sections: [],
  invited_by_name: 'Owner',
  expires_at: '2026-12-01T00:00:00Z',
  status: 'pending',
  expired: false,
  accepted: false,
  cancelled: false,
  registration_open: true,
}

function makeApi(overrides: Partial<InvitationApi> = {}) {
  return {
    preview: vi.fn(async () => preview),
    accept: vi.fn(async () => ({
      company_id: 'co-1',
      company_slug: 'cedar-ridge-trading',
      company_name: 'Cedar Ridge Trading',
      role: 'accountant',
      next: '/cedar-ridge-trading/dashboard',
    })),
    register: vi.fn(async () => ({ company_slug: 'cedar-ridge-trading', next: '/login' })),
    ...overrides,
  } as InvitationApi
}

async function mountView(api: InvitationApi) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/invitations/:token/accept', name: 'invitation-accept', component: InvitationAcceptView },
      { path: '/login', name: 'staff-login', component: { template: '<div />' } },
      { path: '/register', name: 'staff-register', component: { template: '<div />' } },
      { path: '/:company/dashboard', name: 'staff-home', component: { template: '<div />' } },
    ],
  })
  await router.push('/invitations/token-123/accept')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(InvitationAcceptView, {
    props: { api },
    global: { plugins: [router, i18n] },
  })
  await flushPromises()
  return { wrapper, router }
}

describe('InvitationAcceptView', () => {
  it('renders the invitation and registers a new account through the link', async () => {
    const api = makeApi()
    const { wrapper } = await mountView(api)

    expect(api.preview).toHaveBeenCalledWith('token-123')
    expect(wrapper.text()).toContain('Cedar Ridge Trading')
    expect(wrapper.text()).toContain('new@example.test')

    await wrapper.get('[data-testid="invitation-name"]').setValue('New Hire')
    await wrapper.get('[data-testid="invitation-password"]').setValue('CorrectHorseBattery9!')
    await wrapper.get('[data-testid="invitation-password-confirm"]').setValue('CorrectHorseBattery9!')
    await wrapper.get('[data-testid="invitation-terms"]').setValue(true)
    await wrapper.get('[data-testid="invitation-register-form"]').trigger('submit')
    await flushPromises()

    expect(api.register).toHaveBeenCalledWith('token-123', {
      name: 'New Hire',
      email: 'new@example.test',
      password: 'CorrectHorseBattery9!',
      passwordConfirm: 'CorrectHorseBattery9!',
      terms: true,
    })
    expect(wrapper.text()).toContain('Account created.')
  })

  it('shows registration as closed when the setting is off', async () => {
    const api = makeApi({
      preview: vi.fn(async () => ({ ...preview, registration_open: false })),
    })
    const { wrapper } = await mountView(api)

    expect(wrapper.get('[data-testid="invitation-registration-closed"]').text()).toContain(
      'Registration is currently closed.',
    )
    expect(wrapper.find('[data-testid="invitation-register-form"]').exists()).toBe(false)
  })

  it('reports expired and invalid invitations', async () => {
    const expired = makeApi({
      preview: vi.fn(async () => ({ ...preview, status: 'expired' as const, expired: true })),
    })
    const first = await mountView(expired)
    expect(first.wrapper.text()).toContain('This invitation has expired.')

    const invalid = makeApi({
      preview: vi.fn(async () => {
        throw new InvitationApiError(404, 'not found')
      }),
    })
    const second = await mountView(invalid)
    expect(second.wrapper.text()).toContain('This invitation link is not valid.')
  })
})
