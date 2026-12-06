// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createBankingApi } from '@/banking/api'
import { createInventoryApi } from '@/inventory/api'
import ListCsvImport from './ListCsvImport.vue'
import { createReferenceListsApi } from './api'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function result(rows: number, errors: { row: number; message: string }[] = [], action = 'create') {
  return {
    is_dry_run: true, errors, created_ids: [], summary: { created: 1, skipped_existing: 0, rows },
    preview_rows: Array.from({ length: rows }, (_, i) => ({ row: i + 2, name: `Row${i}`, action })),
  }
}

type Reply = unknown | Error
function setup(list: 'items' | 'item-categories', replies: Reply[]) {
  const calls: { url: string; init: RequestInit }[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    calls.push({ url, init })
    const reply = replies.shift()
    if (reply instanceof Error) throw reply
    return new Response(JSON.stringify(reply))
  }))
  const wrapper = mount(ListCsvImport, { props: { slug: 'acme', list } })
  const button = (label: string) => wrapper.findAll('button').find((row) => row.text().startsWith(label))!
  const choose = async (file?: File) => {
    const input = wrapper.get<HTMLInputElement>('input[type="file"]')
    Object.defineProperty(input.element, 'files', { configurable: true, value: file ? [file] : [] })
    await input.trigger('change')
  }
  return { wrapper, calls, button, choose }
}
const csv = () => new File(['name\nBolt\n'], 'list.csv', { type: 'text/csv' })

describe('ListCsvImport', () => {
  it('previews, imports and reports the count', async () => {
    const { wrapper, calls, button, choose } = setup('item-categories', [result(60), { ...result(1), summary: { created: 7, skipped_existing: 0, rows: 7 } }])
    await button('Import').trigger('click')
    await choose(csv())
    expect(button('Import').element.disabled).toBe(true)
    await button('Preview').trigger('click')
    await flushPromises()
    expect(calls[0].url).toContain('/settings/lists/item-categories/import/preview')
    expect((calls[0].init.body as FormData).get('file')).toBeInstanceOf(File)
    expect(wrapper.findAll('tbody tr')).toHaveLength(50)
    expect(wrapper.emitted('imported')).toBeUndefined()
    await button('Import 60').trigger('click')
    await flushPromises()
    expect(calls[1].url).toContain('/settings/lists/item-categories/import/commit')
    expect(wrapper.emitted('imported')).toEqual([[7]])
    expect(wrapper.find('section').exists()).toBe(false)
  })

  it('cannot import rows with errors, rows that all exist, or a file not yet previewed', async () => {
    const { wrapper, button, choose } = setup('items', [result(1, [{ row: 3, message: 'name is required.' }]), result(1, [], 'skip (exists)'), result(1)])
    await button('Import').trigger('click')
    for (const shown of ['Row 3: name is required.', 'skip (exists)']) {
      await choose(csv())
      await button('Preview').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain(shown)
      expect(button('Import').element.disabled).toBe(true)
    }
    await button('Preview').trigger('click')
    await flushPromises()
    expect(button('Import').element.disabled).toBe(false)
    await choose(csv())
    expect(button('Import').element.disabled).toBe(true)
    expect(wrapper.find('tbody').exists()).toBe(false)
  })

  it('keeps the form open when the server refuses rows on import', async () => {
    const { wrapper, button, choose } = setup('items', [result(1), result(1, [{ row: 2, message: 'Tax code gone.' }])])
    await button('Import').trigger('click')
    await choose(csv())
    await button('Preview').trigger('click')
    await flushPromises()
    await button('Import 1').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Tax code gone.')
    expect(wrapper.emitted('imported')).toBeUndefined()
  })

  it('refuses a large file before sending it, and shows a failed request', async () => {
    const { wrapper, calls, button, choose } = setup('items', [new Error('Offline.')])
    await button('Import').trigger('click')
    const big = csv()
    Object.defineProperty(big, 'size', { value: 2 * 1024 * 1024 + 1 })
    await choose(big)
    await button('Preview').trigger('click')
    await flushPromises()
    expect(calls).toHaveLength(0)
    expect(wrapper.text()).toContain('up to 2 MB.')
    await choose(csv())
    await button('Preview').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Offline.')
  })

  it('downloads the template of its own list', async () => {
    const { calls, button } = setup('item-categories', [{}])
    await button('Import').trigger('click')
    await button('Download').trigger('click')
    await flushPromises()
    expect(calls[0].url).toContain('/settings/lists/item-categories/template')
  })
})

describe('Lists requests', () => {
  it('sends the lease with an item update and the rows with a receipt export', async () => {
    const calls: { url: string; init: RequestInit }[] = []
    const fetchImpl = vi.fn(async (url: string, init: RequestInit) => {
      calls.push({ url, init })
      return new Response('{"items":[]}')
    }) as unknown as typeof fetch
    await createInventoryApi({ fetchImpl }).updateItem('acme', 2, {} as never, { token: 'tok', version: 'v2' })
    const headers = new Headers(calls[0].init.headers)
    expect([headers.get('X-Edit-Lock-Token'), headers.get('X-Edit-Lock-Version')]).toEqual(['tok', 'v2'])
    const rows = [{ source: 'sales' as const, id: 21, selected: true }]
    await createBankingApi({ fetchImpl }).exportDepositReceipts!('acme', 'xlsx', { date: '2026-05-04', rows })
    expect(calls[1].url).toMatch(/undeposited-receipts\/export\/xlsx$/)
    expect(JSON.parse(String(calls[1].init.body))).toEqual({ date: '2026-05-04', rows })
    await createReferenceListsApi({ fetchImpl }).accountOptions('acme', 'asset-categories')
    expect(calls[2].url).toContain('/settings/lists/asset-categories/account-options')
  })
})
