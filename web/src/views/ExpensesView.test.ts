// @vitest-environment happy-dom
import { chooseCombo } from '@/components/ui/comboTestUtils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { ExpensesApiError, type ExpenseOptions, type ExpenseResult, type ExpensesApi } from '@/expenses/api'
import type { ExpenseEditLocks } from '@/expenses/editLock'
import { en } from '@/i18n/en'
import ExpensesView from '@/views/ExpensesView.vue'

const options: ExpenseOptions = {
  payment_accounts: [
    { id: 7, code: '1010', name: 'Chequing', currency_code: 'CAD', active: true },
    { id: 8, code: '1020', name: 'USD Bank', currency_code: 'USD', active: true },
  ],
  line_accounts: [
    { id: 20, code: '6100', name: 'Meals', currency_code: 'CAD', active: true },
    { id: 21, code: '6999', name: 'Old', currency_code: 'CAD', active: false },
  ],
  payment_methods: [
    { id: 3, name: 'Interac', active: true },
    { id: 4, name: 'Retired card', active: false },
  ],
  payees: [{ id: 4, name: 'Northwind', account_no: 'NW-4', active: true }, { id: 5, name: 'Cafe', account_no: 'CAFE-5', active: true }],
  tax_codes: [
    { id: 1, code: 'GST', name: 'GST (5%)', rate_percent: '5', is_recoverable: true, active: true },
    { id: 2, code: 'PST', name: 'PST', rate_percent: '7', is_recoverable: false, active: true },
  ],
  currency_code: 'CAD',
  today: '2026-11-27',
}

function expense(overrides: Partial<ExpenseResult> = {}): ExpenseResult {
  return {
    id: 9,
    payment_account_id: 7,
    payment_method_id: 3,
    reference: 'E-1',
    expense_date: '2026-11-27',
    payee_contact_id: 4,
    payee_name: 'Northwind',
    memo: 'lunch',
    subtotal_cents: 10000,
    tax_cents: 0,
    secondary_tax_cents: 700,
    amount_cents: 10700,
    currency_code: 'CAD',
    status: 'draft',
    lines: [{
      id: 1,
      account_id: 20,
      description: 'Meals',
      amount_cents: 10000,
      tax_code_id: 1,
      tax_cents: 0,
      tax_override_cents: 0,
      secondary_tax_code_id: 2,
      secondary_tax_cents: 700,
      line_total_cents: 10700,
      line_order: 1,
    }],
    updated: '2026-11-27 00:00:00.000Z',
    record_id: 'expense-record-9',
    ...overrides,
  }
}

function makeApi(items: ExpenseResult[] = [expense(), expense({ id: 10, status: 'posted', reference: 'E-2', payee_name: 'Cafe' })]) {
  const listExpenses = vi.fn(async () => ({ items }))
  const getExpense = vi.fn(async () => expense())
  const getOptions = vi.fn(async () => options)
  const createExpense = vi.fn(async () => expense())
  const updateExpense = vi.fn(async () => expense())
  const deleteExpense = vi.fn(async () => undefined)
  const postExpense = vi.fn(async () => expense({ status: 'posted' }))
  const voidExpense = vi.fn(async () => expense({ status: 'void' }))
  const api: ExpensesApi = {
    listExpenses,
    getExpense,
    getOptions,
    createExpense,
    updateExpense,
    deleteExpense,
    postExpense,
    voidExpense,
  }
  return { api, listExpenses, getExpense, getOptions, createExpense, updateExpense, deleteExpense, postExpense, voidExpense }
}

function heldLocks(): ExpenseEditLocks {
  return {
    acquire: vi.fn(async () => ({ acquired: true, token: 't'.repeat(40), version: 'v'.repeat(20), noun: 'expense' })),
    heartbeat: vi.fn(async () => ({ status: 'held', version: 'v'.repeat(20) })),
    release: vi.fn(async () => undefined),
  }
}

async function mountAt(path: string, api: ExpensesApi, locks: ExpenseEditLocks = heldLocks()) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:company/expenses/create', name: 'expenses-create', component: ExpensesView },
      { path: '/:company/expenses/:id/edit', name: 'expenses-edit', component: ExpensesView },
      { path: '/:company/expenses/:id', name: 'expenses-show', component: ExpensesView },
      { path: '/:company/expenses', name: 'expenses', component: ExpensesView },
    ],
  })
  await router.push(path)
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(ExpensesView, { props: { api, locks, references: { get: async (_slug, kind) => ({ kind, items: [] }) } }, global: { plugins: [router, i18n] } })
  await flushPromises()
  return wrapper
}

afterEach(() => {
  vi.clearAllMocks()
})

function callArg<T>(mock: { mock: { calls: unknown[][] } }, index: number, arg: number): T {
  return mock.mock.calls[index]?.[arg] as T
}

describe('ExpensesView', () => {
  it('lists pay-now expenses and applies filters', async () => {
    const fake = makeApi()
    const wrapper = await mountAt('/acme/expenses', fake.api)
    expect(wrapper.get('h1').text()).toBe('Expenses')
    expect(wrapper.get('[data-testid="expense-table"]').text()).toContain('Northwind')
    expect(wrapper.get('[data-testid="expense-table"]').text()).toContain('107.00')
    expect(wrapper.get('[data-testid="expense-status-9"]').text()).toBe('Draft')
    expect(wrapper.get('[data-testid="expense-status-10"]').text()).toBe('Posted')

    await wrapper.get('[data-testid="expense-search"]').setValue('cafe')
    await wrapper.get('[data-testid="expense-status-filter"]').setValue('posted')
    await wrapper.get('[data-testid="expense-method-filter"]').setValue('3')
    await wrapper.get('[data-testid="expense-account-filter"]').setValue('7')
    await wrapper.get('[data-testid="expense-payee-filter"]').setValue('4')
    await wrapper.get('[data-testid="expense-from"]').setValue('2026-11-01')
    await wrapper.get('[data-testid="expense-to"]').setValue('2026-11-30')
    await wrapper.get('[data-testid="expense-filters"]').trigger('submit')
    await flushPromises()

    expect(fake.listExpenses).toHaveBeenLastCalledWith('acme', {
      search: 'cafe',
      status: 'posted',
      from_date: '2026-11-01',
      to_date: '2026-11-30',
      payment_account_id: 7,
      payment_method_id: 3,
      payee_contact_id: 4,
      page: 1,
      per_page: 25,
    })
  })

  it('updates expense search as the user types', async () => {
    const fake = makeApi()
    const wrapper = await mountAt('/acme/expenses', fake.api)
    vi.useFakeTimers()
    try {
      await wrapper.get('[data-testid="expense-search"]').setValue('Lunch')
      await vi.advanceTimersByTimeAsync(300)
      expect(fake.listExpenses).toHaveBeenLastCalledWith('acme', expect.objectContaining({ search: 'Lunch' }))
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('applies the payment-method filter on change', async () => {
    const fake = makeApi()
    const wrapper = await mountAt('/acme/expenses', fake.api)
    await wrapper.get('[data-testid="expense-method-filter"]').setValue('3')
    await flushPromises()
    expect(fake.listExpenses).toHaveBeenLastCalledWith('acme', expect.objectContaining({ payment_method_id: 3 }))
  })

  it('tabs from the last enabled field into a new expense account picker', async () => {
    const wrapper = await mountAt('/acme/expenses/create', makeApi().api)
    document.body.append(wrapper.element)
    await wrapper.get('[data-testid="line-location"]').trigger('keydown', { key: 'Tab' })
    const rows = wrapper.findAll('[data-testid="expense-line"]')
    expect(rows).toHaveLength(2)
    expect(document.activeElement).toBe(rows[1]!.get('[data-testid="line-account"]').element)
    wrapper.unmount()
  })

  it.each(['picker', 'manual field'])('creates a typed payee through the %s', async (method) => {
    const fake = makeApi()
    const wrapper = await mountAt('/acme/expenses/create', fake.api)
    if (method === 'picker') {
      const payee = wrapper.get('[data-testid="expense-payee"]')
      await chooseCombo(payee, 4)
      await payee.setValue('One-off Payee')
      await payee.trigger('keydown', { key: 'Enter' })
    } else {
      await wrapper.get('[data-testid="expense-new-payee-start"]').trigger('click')
      await wrapper.get('[data-testid="expense-new-payee"]').setValue('One-off Payee')
    }
    await chooseCombo(wrapper.get('[data-testid="line-account"]'), '20')
    await wrapper.get('[data-testid="line-amount"]').setValue('10.00')
    await wrapper.get('[data-testid="save-draft"]').trigger('click')
    await flushPromises()

    expect(fake.createExpense).toHaveBeenCalledWith('acme', expect.objectContaining({
      new_payee_name: 'One-off Payee',
    }), expect.any(String))
  })

  it('uses the selected payee and keeps a memo when another payee is chosen', async () => {
    const fake = makeApi()
    const wrapper = await mountAt('/acme/expenses/create', fake.api)
    const payee = wrapper.get('[data-testid="expense-payee"]')
    const memo = wrapper.get<HTMLInputElement>('[data-testid="expense-memo"]')
    await chooseCombo(payee, 4)
    expect(memo.element.value).toBe('NW-4')
    await memo.setValue('Explicit memo')
    await chooseCombo(payee, 5)
    expect(memo.element.value).toBe('Explicit memo')
    expect(wrapper.get<HTMLInputElement>('[data-testid="expense-payee-name"]').element.value).toBe('Cafe')
    await chooseCombo(wrapper.get('[data-testid="line-account"]'), 20)
    await wrapper.get('[data-testid="line-amount"]').setValue('10.00')
    await wrapper.get('[data-testid="save-draft"]').trigger('click')
    await flushPromises()
    expect(fake.createExpense).toHaveBeenCalledWith('acme', expect.objectContaining({
      payee_contact_id: 5, memo: 'Explicit memo',
    }), expect.any(String))
  })

  it('saves a name-only draft with an explicit zero tax override', async () => {
    const fake = makeApi()
    const wrapper = await mountAt('/acme/expenses/create', fake.api)
    expect(fake.getOptions).toHaveBeenCalledWith('acme')
    await wrapper.get('[data-testid="expense-method"]').setValue('3')
    await wrapper.get('[data-testid="expense-reference"]').setValue('E-1')
    await wrapper.get('[data-testid="expense-payee-name"]').setValue('Cafe')
    await wrapper.get('[data-testid="expense-memo"]').setValue('lunch')
    await chooseCombo(wrapper.get('[data-testid="line-account"]'), '20')
    await wrapper.get('[data-testid="line-description"]').setValue('Meals')
    await wrapper.get('[data-testid="line-amount"]').setValue('100.00')
    await chooseCombo(wrapper.get('[data-testid="line-tax"]'), '1')
    await wrapper.get('[data-testid="line-tax-override"]').setValue('0.00')
    await chooseCombo(wrapper.get('[data-testid="line-secondary-tax"]'), '2')
    expect(wrapper.get('[data-testid="expense-total"]').text()).toBe('107.00')
    expect(wrapper.get('[data-testid="expense-tax-row"]').text()).toContain('7.00')

    fake.createExpense.mockRejectedValueOnce(new ExpensesApiError(0, 'network'))
    await wrapper.get('[data-testid="save-draft"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="save-draft"]').trigger('click')
    await flushPromises()

    expect(fake.createExpense).toHaveBeenCalledWith('acme', {
      payment_account_id: 7,
      payment_method_id: 3,
      reference: 'E-1',
      expense_date: '2026-11-27',
      payee_name: 'Cafe',
      memo: 'lunch',
      lines: [{
        account_id: 20,
        description: 'Meals',
        amount_cents: 10000,
        tax_code_id: 1,
        tax_override_cents: 0,
        secondary_tax_code_id: 2,
      }],
    }, expect.any(String))
    expect(callArg<string>(fake.createExpense, 0, 2)).toBe(callArg<string>(fake.createExpense, 1, 2))
  })

  it('posts after confirmation and retries that confirmed request with the same key', async () => {
    const fake = makeApi()
    fake.postExpense
      .mockRejectedValueOnce(new ExpensesApiError(409, 'Confirm the backdated expense warning before continuing.', {
        data: { confirmation_required: true },
      }))
      .mockRejectedValueOnce(new ExpensesApiError(0, 'network'))
      .mockResolvedValueOnce(expense({ status: 'posted' }))
    const wrapper = await mountAt('/acme/expenses/create', fake.api)
    await wrapper.get('[data-testid="expense-payee-name"]').setValue('Cafe')
    await chooseCombo(wrapper.get('[data-testid="line-account"]'), '20')
    await wrapper.get('[data-testid="line-amount"]').setValue('10.00')
    await wrapper.get('[data-testid="expense-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="confirm-warning"]').text()).toContain('backdated')
    await wrapper.get('[data-testid="confirm-warning-accept"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-warning-accept"]').trigger('click')
    await flushPromises()

    const keys = [0, 1, 2].map((index) => callArg<string>(fake.postExpense, index, 3))
    expect(keys[0]).not.toBe(keys[1])
    expect(keys[1]).toBe(keys[2])
    expect(callArg(fake.postExpense, 0, 2)).toEqual({})
    expect(callArg(fake.postExpense, 1, 2)).toEqual({ confirm_warnings: true })
    expect(callArg(fake.postExpense, 2, 2)).toEqual({ confirm_warnings: true })
    expect(callArg<string>(fake.createExpense, 0, 2)).toBe(callArg<string>(fake.updateExpense, 0, 3))
  })

  it('dismisses a server warning without confirming the post', async () => {
    const fake = makeApi()
    fake.postExpense.mockRejectedValueOnce(new ExpensesApiError(409, 'Backdated', {
      data: { confirmation_required: true },
    }))
    const wrapper = await mountAt('/acme/expenses/create', fake.api)
    await wrapper.get('[data-testid="expense-payee-name"]').setValue('Cafe')
    await chooseCombo(wrapper.get('[data-testid="line-account"]'), 20)
    await wrapper.get('[data-testid="line-amount"]').setValue('10.00')
    await wrapper.get('[data-testid="expense-form"]').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-testid="confirm-warning"]').exists()).toBe(true)
    await wrapper.get('dialog[aria-label="Confirm expense"]').trigger('cancel')
    expect(wrapper.find('[data-testid="confirm-warning"]').exists()).toBe(false)
    expect(fake.postExpense).toHaveBeenCalledTimes(1)
  })

  it('shows a posted expense and voids it with a stable key', async () => {
    const fake = makeApi()
    fake.getExpense.mockResolvedValue(expense({
      status: 'posted',
      journal_entry_no: 'JE-9',
    }))
    fake.voidExpense
      .mockRejectedValueOnce(new ExpensesApiError(0, 'network'))
      .mockResolvedValueOnce(expense({ status: 'void' }))
    const wrapper = await mountAt('/acme/expenses/9', fake.api)
    expect(fake.getOptions).toHaveBeenCalledWith('acme', 9)
    expect(wrapper.get('[data-testid="expense-status"]').text()).toBe('Posted')
    expect(wrapper.get('[data-testid="expense-amount"]').text()).toBe('107.00')
    expect(wrapper.get('[data-testid="expense-gl-entry"]').text()).toContain('JE-9')
    expect(wrapper.find('[data-testid="edit-expense"]').exists()).toBe(false)

    await wrapper.get('[data-testid="void-expense"]').trigger('click')
    await wrapper.get('dialog[aria-label="Void expense"]').trigger('cancel')
    expect(wrapper.find('[data-testid="confirm-void-accept"]').exists()).toBe(false)
    expect(fake.voidExpense).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="void-expense"]').trigger('click')
    expect(wrapper.get('[data-testid="void-date"]').element).toHaveProperty('value', '2026-11-27')
    await wrapper.get('[data-testid="confirm-void-accept"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-void-accept"]').trigger('click')
    await flushPromises()
    expect(callArg<string>(fake.voidExpense, 0, 3)).toBe(callArg<string>(fake.voidExpense, 1, 3))
    expect(callArg(fake.voidExpense, 0, 2)).toEqual({ void_date: '2026-11-27' })
  })

  it('deletes a draft from the detail page', async () => {
    const fake = makeApi()
    const wrapper = await mountAt('/acme/expenses/9', fake.api)
    await wrapper.get('[data-testid="delete-expense"]').trigger('click')
    await wrapper.get('dialog[aria-label="Delete expense"]').trigger('cancel')
    expect(wrapper.find('[data-testid="confirm-delete-accept"]').exists()).toBe(false)
    expect(fake.deleteExpense).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="delete-expense"]').trigger('click')
    await wrapper.get('[data-testid="confirm-delete-accept"]').trigger('click')
    await flushPromises()
    expect(fake.deleteExpense).toHaveBeenCalledWith('acme', 9, expect.any(String))
  })

  it('posts a foreign-currency draft with a rate override and shows the locked rate and home amount', async () => {
    const fake = makeApi()
    const posted = expense({ status: 'posted', payment_account_id: 8, currency_code: 'USD', fx_rate: '1.35', home_amount_cents: 1350 })
    fake.postExpense.mockResolvedValue(posted)
    fake.getExpense.mockResolvedValue(posted)
    const wrapper = await mountAt('/acme/expenses/create', fake.api)
    await chooseCombo(wrapper.get('[data-testid="expense-account"]'), '8')
    await wrapper.get('[data-testid="expense-fx-rate"]').setValue('1.35')
    await wrapper.get('[data-testid="expense-payee-name"]').setValue('Cafe')
    await chooseCombo(wrapper.get('[data-testid="line-account"]'), '20')
    await wrapper.get('[data-testid="line-amount"]').setValue('10.00')
    await wrapper.get('[data-testid="expense-form"]').trigger('submit')
    await flushPromises()
    expect(fake.createExpense).toHaveBeenCalledWith('acme', expect.objectContaining({
      payment_account_id: 8, fx_rate: '1.35',
    }), expect.any(String))
    expect(wrapper.get('[data-testid="expense-locked-rate"]').text()).toContain('1.35')
    expect(wrapper.get('[data-testid="expense-home-amount"]').text()).toContain('13.50 CAD')
  })

  it('retains an existing foreign draft rate when editing', async () => {
    const fake = makeApi()
    const locks = heldLocks()
    fake.getExpense.mockResolvedValue(expense({ payment_account_id: 8, currency_code: 'USD', fx_rate: '1.35' }))
    const wrapper = await mountAt('/acme/expenses/9/edit', fake.api, locks)
    expect((wrapper.get('[data-testid="expense-fx-rate"]').element as HTMLInputElement).value).toBe('1.35')
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'expense-record-9')
    await wrapper.get('[data-testid="save-draft"]').trigger('click')
    await flushPromises()
    expect(fake.updateExpense).toHaveBeenCalledWith('acme', 9, expect.any(Object), expect.any(String), {
      token: 't'.repeat(40),
      version: 'v'.repeat(20),
    })
    wrapper.unmount()
    await flushPromises()
    expect(locks.release).toHaveBeenCalledWith('t'.repeat(40))
  })

  it('hides the edit form when someone else holds the expense', async () => {
    const fake = makeApi()
    const locks = heldLocks()
    locks.acquire = vi.fn(async () => ({
      acquired: false,
      message: 'Quinn is editing this expense. Try again when they are done.',
      holder_name: 'Quinn',
    }))
    const wrapper = await mountAt('/acme/expenses/9/edit', fake.api, locks)
    expect(wrapper.get('[data-testid="expense-lock-blocked"]').text()).toContain('Quinn')
    expect(wrapper.find('[data-testid="expense-form"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="expense-lock-takeover"]').exists()).toBe(false)
  })

  it('reloads a stale edit form and shows the read-only holder banner', async () => {
    const fake = makeApi()
    const locks = heldLocks()
    locks.acquire = vi.fn(async () => ({
      acquired: true,
      token: 't'.repeat(40),
      version: 'v'.repeat(20),
      changed_at_ms: Date.now() + 60_000,
    }))
    const wrapper = await mountAt('/acme/expenses/9/edit', fake.api, locks)
    expect(fake.getExpense).toHaveBeenCalledTimes(2)
    wrapper.get('[data-testid="expense-form"]')
    wrapper.unmount()

    fake.getExpense.mockResolvedValue(expense({
      edit_lock: {
        noun: 'expense',
        holder_name: 'Quinn',
        message: 'Quinn is editing this expense.',
        can_take_over: true,
        since_ms: 1,
        last_active_ms: 1,
      },
    }))
    const show = await mountAt('/acme/expenses/9', fake.api, locks)
    expect(show.get('[data-testid="expense-lock-banner"]').text()).toContain('Quinn')
    await show.get('[data-testid="expense-lock-takeover"]').trigger('click')
    await flushPromises()
    expect(locks.acquire).toHaveBeenCalledWith('acme', 'expense-record-9', true)
  })
})
