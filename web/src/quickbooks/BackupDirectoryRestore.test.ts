// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ClientResponseError } from 'pocketbase'
import { en } from '@/i18n/en'
import BackupDirectoryRestore from './BackupDirectoryRestore.vue'
import type { BackupDirectoryApi, BackupDirectoryPlan, BackupDirectoryReview, BackupDirectoryRow } from './backupDirectoryApi'

enableAutoUnmount(afterEach)

const props = { slug: 'north', runId: 'run-1', jobId: 'backup-1', fence: 2, sourceHash: 'sha' }
const customer: BackupDirectoryRow = { role: 'customer', id: 7, name: 'Acme', action: 'eligible' }
const job: BackupDirectoryRow = {
  role: 'job', id: 8, name: 'Acme:Kitchen', parent: { role: 'customer', id: 7 }, action: 'eligible',
}
const classification: BackupDirectoryRow = { role: 'class', id: 7, name: 'Retail', action: 'eligible' }
const vendor: BackupDirectoryRow = {
  role: 'vendor', id: 9, name: 'Truncated vendor', action: 'ineligible', reason: 'source_list_truncated',
}
const review: BackupDirectoryReview = {
  source_sha256: 'sha', fencing_token: 2, decoder: 'legacy-qbb-v3', scope: 'decoded_names_and_relationships',
  native_active_status: 'unknown', selection_limit: 3, diagnostic: 'directory_preview_truncated', truncated: true,
  shown_totals: { customer: 1, job: 1, vendor: 1, class: 1 },
  decoded_totals: { customer: 1, job: 1, vendor: 2, class: 1 },
  rows: [customer, job, vendor, classification],
}
const destination = { destination: 'North Company', created: 0, matched: 0 }
const approval = 'a'.repeat(64)

function setup(overrides: Partial<BackupDirectoryApi> = {}, extra: { roles?: BackupDirectoryRow['role'][] } = {}) {
  const api = {
    review: vi.fn(overrides.review ?? (async () => review)),
    preview: vi.fn(overrides.preview ?? (async () => destination)),
    commit: vi.fn(overrides.commit ?? (async () => ({ ...destination, created: 1, matched: 1 }))),
  } satisfies BackupDirectoryApi
  const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })
  const wrapper = mount(BackupDirectoryRestore, { props: { ...props, ...extra, api }, global: { plugins: [i18n] } })
  function button(text: string) {
    const match = wrapper.findAll('button').find((entry) => entry.text() === text)
    if (!match) throw new Error(`Missing button: ${text}`)
    return match
  }
  function checkbox(name: string) {
    return wrapper.get<HTMLInputElement>(`input[aria-label="${name}"]`)
  }
  async function load() {
    await button('Review directory records').trigger('click')
    await flushPromises()
  }
  return { api, wrapper, button, checkbox, load }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => { resolve = done })
  return { promise, resolve }
}

describe('Backup directory restore', () => {
  it('reports truncation, role totals and an explicit job prerequisite', async () => {
    const { wrapper, api, button, checkbox, load } = setup({
      preview: async () => ({
        ...destination,
        rows: [{ ...job, action: 'ineligible', reason: 'job_parent_not_restored_or_selected' }],
      }),
    })
    await load()
    expect(wrapper.text()).toContain('The server limited how many decoded directory records are shown.')
    const action = wrapper.get('tbody tr').findAll('td').at(-1)
    expect(action?.classes()).toContain('whitespace-nowrap')
    expect(action?.classes()).not.toContain('wrap-anywhere')
    expect(wrapper.get('tbody tr').findAll('td')[3].classes()).toContain('break-words')
    expect(wrapper.text()).toContain('Vendor (1 shown of 2 decoded)')
    expect(wrapper.text()).toContain('Acme (Customer #7)')
    expect(wrapper.text()).toContain('The source list is incomplete.')
    expect(wrapper.find('input[aria-label*="Truncated vendor"]').exists()).toBe(false)
    await checkbox('Select Acme:Kitchen (Job #8)').setValue(true)
    expect(checkbox('Select Acme (Customer #7)').element.checked).toBe(false)
    await button('Preview selected directory records').trigger('click')
    await flushPromises()
    expect(api.preview).toHaveBeenCalledWith(
      { slug: 'north', runId: 'run-1', jobId: 'backup-1' },
      { source_sha256: 'sha', fencing_token: 2, selected: [{ role: 'job', id: 8 }], create_as_active: false },
    )
    expect(wrapper.text()).toContain('Select this job’s parent or restore its parent first.')
    expect(wrapper.text()).not.toContain('Apply reviewed directory plan')
    await button('Edit selection').trigger('click')
    expect(checkbox('Select Acme:Kitchen (Job #8)').element.checked).toBe(true)
    expect(checkbox('Select Acme (Customer #7)').element.checked).toBe(false)
  })

  it('requires active creation approval and named destination confirmation, then submits the exact preview selection', async () => {
    const { wrapper, api, button, checkbox, load } = setup({
      preview: async (_, selection) => ({
        ...destination,
        ...(selection.create_as_active ? { approval } : { requires_active_approval: true }),
        rows: [{ ...classification, action: 'match' }, { ...customer, action: 'create' }],
      }),
    })
    await load()
    await checkbox('Select Acme (Customer #7)').setValue(true)
    await wrapper.get('select').setValue('class')
    await checkbox('Select Retail (Class #7)').setValue(true)
    await button('Preview selected directory records').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Approve creating them as active')
    expect(wrapper.text()).not.toContain('Apply reviewed directory plan')
    await button('Edit selection').trigger('click')
    await wrapper.get('label input[type="checkbox"]').setValue(true)
    await button('Preview selected directory records').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('I confirm that the reviewed plan should be applied to North Company.')
    expect(wrapper.text()).toContain('Match existing record')
    expect(wrapper.text()).toContain('Create active record')
    const apply = button('Apply reviewed directory plan')
    expect(apply.attributes('disabled')).toBeDefined()
    await wrapper.get('label input[type="checkbox"]').setValue(true)
    await apply.trigger('click')
    await flushPromises()
    const [context, selection] = api.preview.mock.calls[1]!
    expect(selection?.selected).toEqual([{ role: 'customer', id: 7 }, { role: 'class', id: 7 }])
    expect(api.commit).toHaveBeenCalledWith(context, { ...selection, destination: 'North Company', approval })
    expect(wrapper.text()).toContain('Created 1 active records and matched 1 existing records.')
    expect(wrapper.emitted('committed')).toEqual([[{ ...destination, created: 1, matched: 1 }]])
  })

  it('discards late previews after selection edits and rejects a plan that silently omits a selected row', async () => {
    const stale = deferred<BackupDirectoryPlan>()
    const { wrapper, api, button, checkbox, load } = setup()
    api.preview.mockReturnValueOnce(stale.promise).mockResolvedValueOnce({
      ...destination, approval, rows: [{ ...classification, action: 'match' }],
    })
    await load()
    await checkbox('Select Acme (Customer #7)').setValue(true)
    await button('Preview selected directory records').trigger('click')
    await checkbox('Select Retail (Class #7)').setValue(true)
    await button('Preview selected directory records').trigger('click')
    await flushPromises()
    stale.resolve({ ...destination, approval, rows: [{ ...customer, action: 'match' }] })
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('differs from the selected records')
    expect(wrapper.text()).not.toContain('Apply reviewed directory plan')
    expect(checkbox('Select Retail (Class #7)').element.checked).toBe(true)
  })

  it('discards late reviews and commit receipts once the run, source, or fence changes', async () => {
    const staleReview = deferred<BackupDirectoryReview>()
    const staleCommit = deferred<typeof destination>()
    const { wrapper, api, button, checkbox, load } = setup()
    api.review.mockReturnValueOnce(staleReview.promise)
    await button('Review directory records').trigger('click')
    await wrapper.setProps({ runId: 'run-2', sourceHash: 'new', fence: 3 })
    api.review.mockResolvedValueOnce({ ...review, source_sha256: 'new', fencing_token: 3 })
    await load()
    staleReview.resolve({ ...review, rows: [] })
    await flushPromises()
    await checkbox('Select Acme (Customer #7)').setValue(true)
    api.preview.mockResolvedValueOnce({ ...destination, approval, rows: [{ ...customer, action: 'match' }] })
    await button('Preview selected directory records').trigger('click')
    await flushPromises()
    await wrapper.get('label input[type="checkbox"]').setValue(true)
    api.commit.mockReturnValueOnce(staleCommit.promise)
    await button('Apply reviewed directory plan').trigger('click')
    await wrapper.setProps({ jobId: 'backup-2' })
    staleCommit.resolve(destination)
    await flushPromises()
    expect(wrapper.emitted('committed')).toBeUndefined()
    expect(wrapper.text()).not.toContain('Directory restore applied')
    expect(button('Review directory records').exists()).toBe(true)
  })

  it('retries an unconfirmed commit with the same approval and requires another preview after a conflict', async () => {
    const { wrapper, api, button, checkbox, load } = setup()
    api.preview.mockResolvedValueOnce({ ...destination, approval, rows: [{ ...customer, action: 'match' }] })
    api.commit
      .mockRejectedValueOnce(new ClientResponseError({ status: 0 }))
      .mockRejectedValueOnce(new ClientResponseError({ status: 409, response: { message: 'Destination changed.' } }))
    await load()
    await checkbox('Select Acme (Customer #7)').setValue(true)
    await button('Preview selected directory records').trigger('click')
    await flushPromises()
    await wrapper.get('label input[type="checkbox"]').setValue(true)
    await button('Apply reviewed directory plan').trigger('click')
    await flushPromises()
    await button('Retry reviewed directory plan').trigger('click')
    await flushPromises()
    expect(api.commit.mock.calls[0]).toEqual(api.commit.mock.calls[1])
    expect(wrapper.get('[role="alert"]').text()).toContain('Destination changed.')
    expect(button('Preview selected directory records').attributes('disabled')).toBeUndefined()
    expect(wrapper.text()).not.toContain('Apply reviewed directory plan')
  })

  it('selects the eligible names on a page up to the limit and clears them again', async () => {
    const extra: BackupDirectoryRow = { role: 'vendor', id: 10, name: 'Fourth', action: 'eligible' }
    const { wrapper, button, load } = setup({ review: async () => ({ ...review, rows: [...review.rows, extra] }) })
    await load()
    await button('Select eligible names on this page').trigger('click')
    expect(wrapper.text()).toContain('3 selected · limit 3')
    const checked = wrapper.findAll<HTMLInputElement>('tbody input[type="checkbox"]').filter((entry) => entry.element.checked)
    expect(checked).toHaveLength(3)
    await button('Clear selection on this page').trigger('click')
    expect(wrapper.text()).toContain('0 selected · limit 3')
  })

  it('selects every eligible name across pages up to the limit and clears them all', async () => {
    const many: BackupDirectoryRow[] = Array.from({ length: 230 }, (_, i) => ({ role: 'vendor', id: 1000 + i, name: `Vendor ${i}`, action: 'eligible' }))
    const { wrapper, button, load } = setup({ review: async () => ({ ...review, selection_limit: 150, rows: many }) })
    await load()
    expect(wrapper.text()).not.toContain('Clear all selections')
    await button('Select all eligible names').trigger('click')
    expect(wrapper.text()).toContain('150 selected · limit 150')
    expect(wrapper.text()).not.toContain('Select all eligible names')
    await button('Clear all selections').trigger('click')
    expect(wrapper.text()).toContain('0 selected · limit 150')
    expect(wrapper.text()).toContain('Select all eligible names')
  })

  it('lists only the roles of its step', async () => {
    const { wrapper, load } = setup({}, { roles: ['customer', 'job'] })
    await load()
    const listed = wrapper.get('tbody').text()
    expect(listed).toContain('Acme:Kitchen')
    expect(listed).not.toContain('Truncated vendor')
    expect(listed).not.toContain('Retail')
    const options = wrapper.findAll('select option').map((option) => option.attributes('value'))
    expect(options).toEqual(['', 'customer', 'job'])
  })

  it('hides the Select column when no name can be restored', async () => {
    const { wrapper, load } = setup({ review: async () => ({ ...review, rows: [vendor] }) })
    await load()
    expect(wrapper.find('thead').text()).not.toContain('Select')
    expect(wrapper.text()).not.toContain('Select eligible names on this page')
  })
})
