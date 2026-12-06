// @vitest-environment happy-dom
import { selectCombo } from '@/components/ui/comboTestSupport'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearRememberedMe, rememberMe } from '@/auth/session'
import type { EditLocksApi } from '@/editlock/api'
import { en } from '@/i18n/en'
import type {
  Donation,
  Grant,
  Member,
  MembershipLevel,
  NonprofitApi,
} from '@/nonprofit/api'
import DonationsView from './DonationsView.vue'
import GrantsView from './GrantsView.vue'
import MembersView from './MembersView.vue'
import MembershipLevelsView from './MembershipLevelsView.vue'

afterEach(() => {
  clearRememberedMe()
  vi.clearAllMocks()
})

function donation(overrides: Partial<Donation> = {}): Donation {
  return {
    id: 1,
    record_id: 'don-1',
    donation_no: 'DON-000001',
    status: 'draft',
    gift_type: 'cash',
    donation_date: '2026-03-01',
    amount_cents: 20000,
    is_restricted: false,
    contact_name: 'Alice Donor',
    ...overrides,
  }
}

function grant(overrides: Partial<Grant> = {}): Grant {
  return {
    id: 1,
    record_id: 'gr-1',
    grant_no: 'GR-000001',
    name: 'Operating grant',
    status: 'draft',
    award_amount_cents: 120000,
    is_restricted: true,
    receivable_on_award: false,
    recognition_method: 'manual',
    recognized_to_date_cents: 0,
    deferred_balance_cents: 120000,
    straight_line_amount_cents: 10000,
    recognitions: [],
    ...overrides,
  }
}

function member(overrides: Partial<Member> = {}): Member {
  return {
    id: 1,
    record_id: 'mem-1',
    contact_id: 5,
    contact_name: 'Carol Member',
    member_no: 'MEM-000001',
    effective_dues_cents: 10000,
    dues_cents: null,
    auto_renew: false,
    is_active: true,
    effective_status: 'active',
    open_dues_cents: 10000,
    invoices: [],
    ...overrides,
  }
}

function level(overrides: Partial<MembershipLevel> = {}): MembershipLevel {
  return {
    id: 1,
    record_id: 'lev-1',
    name: 'Individual',
    default_dues_cents: 10000,
    billing_frequency: 'annual',
    revenue_account_id: 9,
    revenue_account_name: 'Donations',
    is_active: true,
    member_count: 1,
    ...overrides,
  }
}

function options() {
  return {
    donors: [{ id: 5, display_name: 'Alice Donor' }],
    deposit_accounts: [{ id: 1, code: '1000', name: 'Chequing' }],
    income_accounts: [{ id: 9, code: '4900', name: 'Donations' }],
    liability_accounts: [{ id: 2, code: '2500', name: 'Deferred' }],
    funds: [{ id: 3, name: 'Building Fund' }],
    tracks_funds: false,
    uses_deferral_method: true,
    next_no: 'DON-000001',
  }
}

function makeDonationApi(rows: Donation[] = [donation()]) {
  const list = vi.fn(async () => ({
    items: rows,
    meta: { page: 1, per_page: 25, total: rows.length, total_pages: 1 },
  }))
  const get = vi.fn(async () => rows[0] as Donation)
  const create = vi.fn(async (_slug: string, payload: unknown) => donation({ id: 2, record_id: 'don-2', ...(payload as Partial<Donation>) }))
  const update = vi.fn(async (_slug: string, id: number) => donation({ id }))
  const post = vi.fn(async () => donation({ status: 'posted', journal_entry_id: 44 }))
  const voidDonation = vi.fn(async () => donation({ status: 'void' }))
  const api = {
    donations: { list, get, create, update, post, void: voidDonation, options: vi.fn(async () => options()) },
  } as unknown as NonprofitApi
  return { api, list, get, create, update, post, voidDonation }
}

function makeGrantApi(rows: Grant[] = [grant()]) {
  const list = vi.fn(async () => ({
    items: rows,
    meta: { page: 1, per_page: 25, total: rows.length, total_pages: 1 },
  }))
  const get = vi.fn(async () => rows[0] as Grant)
  const create = vi.fn(async (_slug: string, payload: unknown) => grant({ id: 2, ...(payload as Partial<Grant>) }))
  const update = vi.fn(async (_slug: string, id: number) => grant({ id }))
  const post = vi.fn(async () => grant({ status: 'active', award_journal_entry_id: 55 }))
  const recognize = vi.fn(async (_slug: string, _id: number, _payload: { amount_cents: number }) =>
    grant({ status: 'active', recognized_to_date_cents: 30000, deferred_balance_cents: 90000, recognitions: [{ id: 1, recognition_date: '2026-04-01', amount_cents: 30000, journal_entry_id: 99 }] }),
  )
  const voidGrant = vi.fn(async () => grant({ status: 'void' }))
  const api = {
    grants: {
      list,
      get,
      create,
      update,
      post,
      recognize,
      void: voidGrant,
      options: vi.fn(async () => ({
        funders: [{ id: 5, display_name: 'Funder' }],
        asset_accounts: [{ id: 1, code: '1000', name: 'Chequing' }],
        liability_accounts: [{ id: 2, code: '2500', name: 'Deferred' }],
        income_accounts: [{ id: 9, code: '4910', name: 'Grant Revenue' }],
        funds: [],
        tracks_funds: false,
        uses_deferral_method: true,
        next_no: 'GR-000001',
      })),
    },
  } as unknown as NonprofitApi
  return { api, list, get, create, post, recognize, voidGrant }
}

function makeMemberApi(rows: Member[] = [member()]) {
  const list = vi.fn(async () => ({
    items: rows,
    meta: { page: 1, per_page: 25, total: rows.length, total_pages: 1 },
  }))
  const get = vi.fn(async () => rows[0] as Member)
  const create = vi.fn(async (_slug: string, payload: unknown) => member({ id: 2, ...(payload as Partial<Member>) }))
  const update = vi.fn(async (_slug: string, id: number) => member({ id }))
  const billDues = vi.fn(async () => ({ id: 77, invoice_no: 'INV-000077' }))
  const renew = vi.fn(async () => member({ expires_on: '2027-12-31' }))
  const api = {
    members: {
      list,
      get,
      create,
      update,
      billDues,
      renew,
      options: vi.fn(async () => ({
        contacts: [{ id: 5, display_name: 'Carol Member' }, { id: 6, display_name: 'Dan Member' }],
        levels: [{ id: 1, name: 'Individual', default_dues_cents: 10000 }],
        next_no: 'MEM-000001',
      })),
    },
  } as unknown as NonprofitApi
  return { api, list, get, create, update, billDues, renew }
}

function makeLevelApi(rows: MembershipLevel[] = [level()]) {
  const list = vi.fn(async () => rows)
  const create = vi.fn(async (_slug: string, payload: unknown) => level({ id: 2, ...(payload as Partial<MembershipLevel>) }))
  const update = vi.fn(async (_slug: string, id: number) => level({ id }))
  const api = {
    levels: {
      list,
      create,
      update,
      options: vi.fn(async () => ({
        income_accounts: [{ id: 9, code: '4900', name: 'Donations' }],
        payment_terms: [{ id: 4, name: 'Net 30' }],
        tax_codes: [{ id: 6, code: 'TAX', name: 'Sales tax' }],
      })),
    },
  } as unknown as NonprofitApi
  return { api, list, create, update }
}

function makeLocks() {
  const acquire = vi.fn(async () => ({
    acquired: true,
    enabled: true,
    token: 't'.repeat(40),
    version: 'v'.repeat(20),
    noun: 'record',
  }))
  const release = vi.fn(async () => {})
  const heartbeat = vi.fn(async () => ({ status: 'held' }))
  const locks = { acquire, release, heartbeat } as unknown as EditLocksApi
  return { locks, acquire, release }
}

async function mountView(component: typeof DonationsView, props: Record<string, unknown>, path: string) {
  rememberMe({
    id: 'user-1',
    email: 'ada@example.test',
    name: 'Ada',
    locale: 'en',
    audience: 'staff',
    companies: [{ id: 'c1', slug: 'acme', name: 'Acme', role: 'owner' }],
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/donations', name: 'donations', component: DonationsView },
      { path: '/:company/donations/create', name: 'donations-create', component: DonationsView },
      { path: '/:company/donations/:donation', name: 'donations-show', component: DonationsView },
      { path: '/:company/donations/:donation/edit', name: 'donations-edit', component: DonationsView },
      { path: '/:company/grants', name: 'grants', component: GrantsView },
      { path: '/:company/grants/create', name: 'grants-create', component: GrantsView },
      { path: '/:company/grants/:grant', name: 'grants-show', component: GrantsView },
      { path: '/:company/grants/:grant/edit', name: 'grants-edit', component: GrantsView },
      { path: '/:company/members', name: 'members', component: MembersView },
      { path: '/:company/members/create', name: 'members-create', component: MembersView },
      { path: '/:company/members/:member', name: 'members-show', component: MembersView },
      { path: '/:company/members/:member/edit', name: 'members-edit', component: MembersView },
      { path: '/:company/settings/lists/membership-levels', name: 'settings-membership-levels', component: MembershipLevelsView },
      { path: '/:company/sales/invoices/:id/edit', name: 'sales-invoices-edit', component: { template: '<div />' } },
      { path: '/:company/accounting/journal-entries/:entry?', name: 'accounting-journals', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', fallbackLocale: 'en', messages: { en } })
  const wrapper = mount(component, { props, global: { plugins: [router, i18n] } })
  await flushPromises()
  await flushPromises()
  return { wrapper, router }
}

describe('nonprofit views', () => {
  it('lists donations and saves a draft', async () => {
    const fake = makeDonationApi()
    const { wrapper, router } = await mountView(DonationsView, { api: fake.api, locks: makeLocks().locks }, '/acme/donations')
    expect(fake.list).toHaveBeenCalledWith('acme', { q: '', status: '', page: 1 })
    expect(wrapper.get('[data-testid="donation-row"]').text()).toContain('DON-000001')
    expect(wrapper.get('[data-testid="donation-row"]').text()).toContain('Alice Donor')

    await router.push('/acme/donations/create')
    await flushPromises()
    await wrapper.get('[data-testid="donation-amount"]').setValue('150.00')
    await selectCombo(wrapper.get('[data-testid="donation-deposit-account"]'), '1')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledTimes(1)
    const payload = fake.create.mock.calls[0]?.[1] as { amount_cents: number; gift_type: string }
    expect(payload.amount_cents).toBe(15000)
    expect(payload.gift_type).toBe('cash')
    expect(router.currentRoute.value.name).toBe('donations-show')
  })

  it('posts a donation with the lease', async () => {
    const fake = makeDonationApi([donation()])
    const locks = makeLocks()
    const { wrapper } = await mountView(DonationsView, { api: fake.api, locks: locks.locks }, '/acme/donations/1')
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'donations', 'don-1', false)
    expect(fake.get).toHaveBeenCalledWith('acme', 1)
    await wrapper.get('[data-testid="donation-post"]').trigger('click')
    await flushPromises()
    expect(fake.post).toHaveBeenCalledWith('acme', 1, { token: 't'.repeat(40), version: 'v'.repeat(20) })
    expect(wrapper.get('[data-testid="donation-status"]').text()).toBe('Posted')
  })

  it('recognizes grant revenue from the show page', async () => {
    const fake = makeGrantApi([grant({ status: 'active', award_journal_entry_id: 55 })])
    const locks = makeLocks()
    const { wrapper } = await mountView(GrantsView, { api: fake.api, locks: locks.locks }, '/acme/grants/1')
    expect(wrapper.get('[data-testid="grant-recognized"]').text()).toContain('0.00')
    await wrapper.get('[data-testid="grant-recognize"]').trigger('click')
    await wrapper.get('[data-testid="grant-recognize-amount"]').setValue('300.00')
    await wrapper.get('[data-testid="grant-recognize-form"]').trigger('submit')
    await flushPromises()
    expect(fake.recognize).toHaveBeenCalledTimes(1)
    const payload = fake.recognize.mock.calls[0]?.[2] as { amount_cents: number }
    expect(payload.amount_cents).toBe(30000)
    expect(wrapper.get('[data-testid="grant-recognized"]').text()).toContain('300.00')
    expect(wrapper.findAll('[data-testid="grant-recognition-row"]')).toHaveLength(1)
  })

  it('creates a member with a new contact in one request', async () => {
    const fake = makeMemberApi([])
    const { wrapper, router } = await mountView(MembersView, { api: fake.api, locks: makeLocks().locks }, '/acme/members/create')
    await wrapper.get('[data-testid="member-new-name"]').setValue('New Member')
    await wrapper.get('[data-testid="member-new-country"]').setValue('us')
    await wrapper.get('[data-testid="member-level"]').setValue('1')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.create).toHaveBeenCalledTimes(1)
    const [, payload, contact] = fake.create.mock.calls[0] as unknown as [
      string,
      { membership_level_id: number },
      { display_name: string; billing_country: string },
    ]
    expect(payload.membership_level_id).toBe(1)
    expect(contact.display_name).toBe('New Member')
    expect(contact.billing_country).toBe('us')
    expect(router.currentRoute.value.name).toBe('members-show')
  })

  it('edits the linked contact of an existing member', async () => {
    const fake = makeMemberApi([member({ contact_id: 5 })])
    const { wrapper } = await mountView(MembersView, { api: fake.api, locks: makeLocks().locks }, '/acme/members/1/edit')
    const select = wrapper.get('[data-testid="member-contact"]')
    expect(select.attributes('disabled')).toBeUndefined()
    await selectCombo(select, '6')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(fake.update).toHaveBeenCalledTimes(1)
    const [, , payload] = fake.update.mock.calls[0] as unknown as [string, number, { contact_id: number }]
    expect(payload.contact_id).toBe(6)
  })

  it('shows open dues and bills them through the invoice screen', async () => {
    const fake = makeMemberApi([member()])
    const list = await mountView(MembersView, { api: fake.api, locks: makeLocks().locks }, '/acme/members')
    expect(list.wrapper.get('[data-testid="member-row"]').text()).toContain('100.00')

    const { wrapper, router } = await mountView(MembersView, { api: fake.api, locks: makeLocks().locks }, '/acme/members/1')
    await wrapper.get('[data-testid="member-bill-dues"]').trigger('click')
    await flushPromises()
    expect(fake.billDues).toHaveBeenCalledWith('acme', 1, expect.anything())
    expect(router.currentRoute.value.name).toBe('sales-invoices-edit')
    expect(router.currentRoute.value.params.id).toBe('77')
  })

  it('edits a membership level under the lease', async () => {
    const fake = makeLevelApi()
    const locks = makeLocks()
    const { wrapper } = await mountView(MembershipLevelsView, { api: fake.api, locks: locks.locks }, '/acme/settings/lists/membership-levels')
    expect(wrapper.get('[data-testid="membership-level-row"]').text()).toContain('Individual')
    await wrapper.get('[data-testid="membership-level-edit"]').trigger('click')
    await flushPromises()
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'membership_levels', 'lev-1', false)
    await wrapper.get('[data-testid="membership-level-name"]').setValue('Family')
    await wrapper.get('[data-testid="membership-level-form"]').trigger('submit')
    await flushPromises()
    expect(fake.update).toHaveBeenCalledTimes(1)
    const [slug, id, payload, lease] = fake.update.mock.calls[0] as unknown as [
      string,
      number,
      { name: string },
      { token: string },
    ]
    expect(slug).toBe('acme')
    expect(id).toBe(1)
    expect(payload.name).toBe('Family')
    expect(lease.token).toBe('t'.repeat(40))
  })
})
