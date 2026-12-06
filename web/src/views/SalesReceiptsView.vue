<script setup lang="ts">
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import SalesLineTable from '@/documents/SalesLineTable.vue'
import SalesLineHeading from '@/documents/SalesLineHeading.vue'
import UiPagination from '@/components/ui/UiPagination.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiRowActions from '@/components/ui/UiRowActions.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import "@/styles/sales.css"
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import UiCombo from '@/components/ui/UiCombo.vue'
import UiContactCombo from '@/components/ui/UiContactCombo'
import UiItemCombo from '@/components/ui/UiItemCombo'
import { comboOptions } from '@/components/ui/comboOptions'
import { documentStatusLabel } from '@/format'
import { usableDefaultTaxCodeId } from '@/documents/taxDefaults'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { centsToDecimalString, formatCents, parseDecimalToCents, todayDateString } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import { useCompanyFeatures } from '@/companies/features'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'
import {
  documentsApi, DocumentsApiError, lineSubtotalCents, parseQuantityToScaledUnits,
  type SalesReceipt, type SalesReceiptLineInput, type SalesReceiptOptions, type SalesReceiptsApi,
} from '@/documents/api'
import { applyCatalogItem, type SalesLineDefaults } from '@/documents/salesLineDefaults'
import { taxCentsFromPercent } from '@/documents/salesTax'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'

const props = defineProps<{ api?: SalesReceiptsApi; locks?: EditLocksApi }>()
const api = props.api ?? documentsApi
const route = useRoute()
const router = useRouter()
const slug = computed(() => String(route.params.company ?? ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const params = computed(() => ({ company: slug.value }))
const mode = computed(() => String(route.name))
const editing = computed(() => mode.value === 'sales-receipts-edit')
const form = computed(() => editing.value || mode.value === 'sales-receipts-create')
const listing = computed(() => mode.value === 'sales-receipts')
const lock = useServerEditLock({ locks: props.locks })

interface Line extends SalesLineDefaults {
  key: number
  item_id: number | null
  quantity: string
  discount: string
  fixedDiscount: number
  serviceDate: string
  class_id: number | null
  location_id: number | null
  fund_id: number | null
}

let nextKey = 0
function newLine(): Line {
  return { key: ++nextKey, item_id: null, account_id: null, description: '', quantity: '1',
    unit_price: '', discount: '', fixedDiscount: 0, serviceDate: '', tax_code_id: null, secondary_tax_code_id: null,
    class_id: null, location_id: null, fund_id: null }
}

const receipts = ref<SalesReceipt[]>([])
const receipt = ref<SalesReceipt | null>(null)
const customers = ref<SalesReceiptOptions['customers']>([])
const accounts = ref<SalesReceiptOptions['accounts']>([])
const items = ref<SalesReceiptOptions['items']>([])
const bundleComponents = ref<SalesReceiptOptions['bundle_components']>([])
const taxes = ref<SalesReceiptOptions['tax_codes']>([])
const methods = ref<SalesReceiptOptions['payment_methods']>([])
const classes = ref<NonNullable<SalesReceiptOptions['classes']>>([])
const locations = ref<NonNullable<SalesReceiptOptions['locations']>>([])
const funds = ref<NonNullable<SalesReceiptOptions['funds']>>([])
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const confirming = ref<'void' | 'delete' | null>(null)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const customer = ref<number | null>(null)
const newCustomerName = ref('')
const number = ref('')
const date = ref(todayDateString())
const deposit = ref<number | null>(null)
const method = ref<number | null>(null)
const reference = ref('')
const memo = ref('')
const lines = ref<Line[]>([])

const bankAccounts = computed(() => accounts.value.filter((a) =>
  (a.active || a.id === deposit.value) && ['bank', 'undeposited_funds'].includes(a.subtype)))
const selectableItems = computed(() => items.value.filter((row) =>
  row.active || lines.value.some((line) => line.item_id === row.id)))
const incomeAccounts = computed(() => accounts.value.filter((a) =>
  (a.active && a.type === 'income') || lines.value.some((line) => line.account_id === a.id)))
const visibleReceipts = computed(() => receipts.value)

function salesReceiptQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

async function loadSalesReceiptList(): Promise<void> {
  const page = await api.listSalesReceipts(slug.value, {
    q: search.value.trim() || undefined,
    page: listPage.value,
    per_page: 25,
  })
  receipts.value = page.items
  listMeta.value = page.meta ?? null
  void router.replace({ query: salesReceiptQuery() })
}

function applySalesReceiptSearch(): void {
  listPage.value = 1
  void loadSalesReceiptList()
}

function changeSalesReceiptPage(page: number): void {
  listPage.value = Math.max(1, page)
  void loadSalesReceiptList()
}
const field = 'ui-field px-3 py-2 text-sm'
const button = 'ui-button ui-button-outline'

function describe(err: unknown): string {
  if (err instanceof DocumentsApiError && err.payload && typeof err.payload === 'object' && 'errors' in err.payload) {
    const fields = err.payload.errors as Record<string, string[]>
    return Object.values(fields).flat().join(' ') || err.message
  }
  return err instanceof Error ? err.message : 'The sales receipt request failed.'
}

function loadForm(value: SalesReceipt | null, options: SalesReceiptOptions): void {
  customer.value = value?.contact_id ?? null
  newCustomerName.value = ''
  number.value = value?.sales_receipt_no ?? options.next_number
  date.value = value?.receipt_date ?? options.today
  deposit.value = value?.deposit_to_account_id ??
    bankAccounts.value.find((a) => a.subtype === 'undeposited_funds')?.id ?? bankAccounts.value[0]?.id ?? null
  method.value = value?.payment_method_id ?? null
  reference.value = value?.reference ?? ''
  memo.value = value?.memo ?? ''
  lines.value = value?.lines?.map((line) => ({
    key: ++nextKey, item_id: line.item_id ?? null, account_id: line.account_id, description: line.description,
    quantity: line.quantity, unit_price: centsToDecimalString(line.unit_price_cents),
    discount: line.line_discount_pct ?? '', fixedDiscount: line.line_discount_cents ?? 0,
    serviceDate: line.service_date ?? '', tax_code_id: line.tax_code_id ?? null,
    secondary_tax_code_id: line.secondary_tax_code_id ?? null,
    class_id: line.class_id ?? null, location_id: line.location_id ?? null, fund_id: line.fund_id ?? null,
  })) ?? [newLine()]
}

watch(() => route.fullPath, async (_, __, onCleanup) => {
  let cancelled = false
  onCleanup(() => { cancelled = true })
  const company = slug.value
  await lock.release()
  if (cancelled || !mode.value.startsWith('sales-receipts')) return
  loading.value = true
  error.value = ''
  confirming.value = null
  receipt.value = null
  try {
    if (listing.value) {
      const page = await api.listSalesReceipts(company, {
        q: search.value.trim() || undefined,
        page: listPage.value,
        per_page: 25,
      })
      if (!cancelled) {
        receipts.value = page.items
        listMeta.value = page.meta ?? null
      }
      return
    }
    const id = Number(route.params.id)
    const current = Number.isSafeInteger(id) && id > 0 ? await api.getSalesReceipt(company, id) : null
    if (cancelled) return
    receipt.value = current
    if (!form.value) {
      if (!current) error.value = 'Sales receipt not found.'
      return
    }
    if (editing.value) {
      if (!current || current.status === 'voided') {
        error.value = 'This sales receipt cannot be edited.'
        return
      }
      await lock.begin(company, 'sales_receipts', current.record_id)
      if (cancelled) return
    }
    const options = await api.getSalesReceiptOptions(company)
    if (cancelled) return
    accounts.value = options.accounts
    customers.value = options.customers.filter((row) => row.active || row.id === current?.contact_id)
    items.value = options.items
    bundleComponents.value = options.bundle_components
    taxes.value = options.tax_codes.filter((row) => row.is_active ||
      current?.lines?.some((line) => row.id === line.tax_code_id || row.id === line.secondary_tax_code_id))
    methods.value = options.payment_methods.filter((row) => row.is_active || row.id === current?.payment_method_id)
    classes.value = options.classes ?? []
    locations.value = options.locations ?? []
    funds.value = options.funds ?? []
    loadForm(current, options)
  } catch (err) {
    if (!cancelled) error.value = describe(err)
  } finally {
    if (!cancelled) loading.value = false
  }
}, { immediate: true })

function chooseItem(line: Line, index: number): void {
  const components = bundleComponents.value.filter((component) => component.bundle_id === line.item_id)
  if (components.length) {
    const expanded = components.flatMap((component) => {
      const item = items.value.find((row) => row.id === component.item_id)
      if (!item) return []
      const child = { ...newLine(), item_id: item.id, quantity: component.quantity }
      return [applyCatalogItem(child, item, centsToDecimalString, taxes.value)]
    })
    if (expanded.length) {
      lines.value.splice(index, 1, ...expanded)
      return
    }
  }
  const item = items.value.find((row) => row.id === line.item_id)
  if (item) {
    const fresh = { ...line, account_id: null, description: '', unit_price: '', tax_code_id: null, secondary_tax_code_id: null }
    Object.assign(line, applyCatalogItem(fresh, item, centsToDecimalString, taxes.value))
  }
}

function chooseCustomer(): void {
  const selected = customers.value.find((row) => row.id === customer.value)
  const code = usableDefaultTaxCodeId(selected?.default_tax_code_id, taxes.value, 'sale_only')
  if (!code) return
  for (const line of lines.value) {
    if (!line.tax_code_id) line.tax_code_id = code
  }
}

function estimate(line: Line): number | null {
  const unit = parseDecimalToCents(line.unit_price)
  if (unit === null) return null
  const gross = lineSubtotalCents(unit, line.quantity)
  if (gross === null) return null
  const discount = line.discount.trim() ? taxCentsFromPercent(gross, line.discount) : line.fixedDiscount
  if (discount === null) return null
  const net = gross - Math.max(0, Math.min(gross, discount))
  const rate = (id: number | null) => taxes.value.find((tax) => tax.id === id)?.rate ?? '0'
  return net + (taxCentsFromPercent(net, rate(line.tax_code_id)) ?? 0) +
    (taxCentsFromPercent(net, rate(line.secondary_tax_code_id)) ?? 0)
}

const total = computed(() => lines.value.reduce((sum, line) => sum + (estimate(line) ?? 0), 0))

async function save(post: boolean): Promise<void> {
  if (busy.value || (editing.value && lock.blocked.value)) return
  error.value = ''
  if (!deposit.value || !date.value) {
    error.value = 'Select a deposit account and receipt date.'
    return
  }
  const payloadLines: SalesReceiptLineInput[] = []
  for (const [index, line] of lines.value.entries()) {
    const price = parseDecimalToCents(line.unit_price)
    const quantity = parseQuantityToScaledUnits(line.quantity)
    if (!line.account_id || price === null || quantity === null || quantity < 0 ||
        (line.discount.trim() && (!/^\d+(?:\.\d+)?$/.test(line.discount.trim()) || Number(line.discount) > 100))) {
      error.value = `Check the account, quantity, price and discount on line ${index + 1}.`
      return
    }
    payloadLines.push({
      account_id: line.account_id, item_id: line.item_id ?? undefined, description: line.description.trim(),
      quantity: line.quantity, unit_price_cents: price, line_tax_cents: 0,
      tax_code_id: line.tax_code_id ?? undefined, secondary_tax_code_id: line.secondary_tax_code_id ?? undefined,
      line_discount_pct: line.discount.trim() || undefined,
      line_discount_cents: line.discount.trim() ? undefined : line.fixedDiscount,
      service_date: line.serviceDate || undefined,
      class_id: line.class_id ?? undefined,
      location_id: line.location_id ?? undefined,
      fund_id: line.fund_id ?? undefined,
    })
  }
  busy.value = true
  try {
    const value = {
      contact_id: customer.value ?? undefined,
      ...(newCustomerName.value.trim() ? { new_contact_name: newCustomerName.value.trim() } : {}),
      sales_receipt_no: number.value.trim(), receipt_date: date.value,
      deposit_to_account_id: deposit.value, payment_method_id: method.value ?? undefined,
      reference: reference.value.trim(), memo: memo.value.trim(), lines: payloadLines, post,
    }
    const current = receipt.value
    const saved = editing.value && current
      ? await api.updateSalesReceipt(slug.value, current.id, { ...value, expected_updated: current.updated }, lock.credentials.value)
      : await api.createSalesReceipt(slug.value, value)
    await router.push({ name: 'sales-receipts-show', params: { ...params.value, id: saved.id } })
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function act(action: 'post' | 'void' | 'delete'): Promise<void> {
  const current = receipt.value
  if (busy.value || !current) return
  busy.value = true
  error.value = ''
  try {
    if (!await lock.begin(slug.value, 'sales_receipts', current.record_id)) {
      error.value = lock.message.value
      return
    }
    if (action === 'delete') {
      await api.deleteSalesReceipt(slug.value, current.id, lock.credentials.value)
      await router.push({ name: 'sales-receipts', params: params.value })
    } else {
      receipt.value = await api.runSalesReceiptAction(slug.value, current.id, action, lock.credentials.value)
    }
    confirming.value = null
  } catch (err) {
    error.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}
const { scheduleSearch } = useSalesListSearch(applySalesReceiptSearch)
</script>

<template>
  <AppShell>
    <RouterLink v-if="!listing" :to="{ name: 'sales-receipts', params }" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline">
      <UiIcon name="chevron-left" /> Sales receipts
    </RouterLink>
    <UiPageHeader :title="listing ? 'Sales receipts' : editing ? 'Edit sales receipt' : form ? 'New sales receipt' : (receipt ? `Sales receipt ${receipt.sales_receipt_no}` : 'Sales receipt')" :description="listing ? 'Paid-in-full sales — revenue and cash booked in one step.' : !form && receipt ? [receipt.contact_name || 'Cash sale', receipt.receipt_date, receipt.deposit_account_name && `Deposited to ${receipt.deposit_account_name}`].filter(Boolean).join(' · ') : undefined">
      <RouterLink v-if="listing" :to="{ name: 'sales-receipts-create', params }" class="ui-button ui-button-primary"><UiIcon name="plus" /> New sales receipt</RouterLink>
      <DocumentPrintButton :company="slug" :path="`sales-receipts/${receipt.id}/print`" v-if="receipt && !form" />
      <div v-if="receipt && !form" class="flex flex-wrap items-center gap-2">
        <UiRowActions label="Actions" text="Actions" testid="sales-receipt-actions-menu">
          <RouterLink v-if="receipt.status !== 'voided'"
        :to="{ name: 'sales-receipts-edit', params: { ...params, id: receipt.id } }" class="ui-menu-item">Edit</RouterLink>
          <button v-if="receipt.status === 'draft'" type="button" class="ui-menu-item" :disabled="busy" @click="act('post')">Post</button>
          <button v-if="receipt.status === 'draft'" type="button" class="ui-menu-item" :disabled="busy" @click="confirming = 'delete'">Delete draft</button>
          <button v-if="receipt.status === 'posted'" type="button" class="ui-menu-item" :disabled="busy" @click="confirming = 'void'">Void</button>
        </UiRowActions>
      </div>
    </UiPageHeader>
    <Notice kind="error" class="mt-4" :message="error" />
    <p v-if="loading" class="mt-5 text-sm text-muted-foreground" role="status">Loading sales receipts…</p>
    <section v-else-if="listing" class="mt-5">
      <div class="mb-4 flex flex-wrap gap-3">
        <input v-model="search" type="search" aria-label="Search sales receipts" placeholder="Search receipt # or customer…" :class="field" class="max-w-sm" @input="scheduleSearch">
        <button type="button" :class="button" @click="applySalesReceiptSearch">Search</button>
      </div>
      <div v-if="visibleReceipts.length" class="ui-card overflow-x-auto sales-card-list">
        <table role="table" class="ui-table">
          <thead role="rowgroup" class="bg-muted"><tr role="row">
            <th role="columnheader" class="p-3">Date</th>
            <th role="columnheader" class="p-3 whitespace-nowrap">Receipt #</th>
            <th role="columnheader" class="p-3">Customer</th>
            <th role="columnheader" class="p-3">Deposited to</th>
            <th role="columnheader" class="p-3 text-right">Total</th>
            <th role="columnheader" class="p-3">Status</th>
          </tr></thead>
          <tbody role="rowgroup">
            <tr role="row" v-for="row in visibleReceipts" :key="row.id" class="border-t border-border">
              <td role="cell" data-card="detail" class="p-3 whitespace-nowrap">{{ row.receipt_date }}</td>
              <td role="cell" data-card="title" class="p-3"><RouterLink class="text-primary hover:underline whitespace-nowrap" :to="{ name: 'sales-receipts-show', params: { ...params, id: row.id } }">{{ row.sales_receipt_no }}</RouterLink></td>
              <td role="cell" data-card="detail" class="p-3">{{ row.contact_name || 'Cash sale' }}</td>
              <td role="cell" data-card="secondary" class="p-3">{{ row.deposit_account_name }}</td>
              <td role="cell" data-card="amount" class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(row.total_cents) }} {{ row.currency_code }}</td>
              <td role="cell" data-card="badge" class="p-3 capitalize"><UiBadge :tone="row.status === 'draft' ? 'warning' : row.status === 'posted' ? 'positive' : 'neutral'">{{ documentStatusLabel(row.status) }}</UiBadge></td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="ui-card px-4 py-8 text-center text-sm text-muted-foreground">No sales receipts yet.</p>

      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="busy"
        @change="changeSalesReceiptPage"
      />
    </section>

    <form v-else-if="form && (!editing || (receipt && receipt.status !== 'voided'))" class="mt-5 space-y-5" @submit.prevent="save(false)">
      <Notice kind="status" :message="lock.message.value" />
      <fieldset :disabled="busy || lock.blocked.value" class="min-w-0 space-y-5">
        <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <label class="space-y-1 text-sm">Customer
            <UiContactCombo v-model="customer" data-testid="sales-receipt-customer" :class="field" @change="chooseCustomer"
              :options="comboOptions(customers, (row) => ({ value: row.id, label: row.display_name }), { value: null, label: 'Cash sale' })" v-model:new-name="newCustomerName" new-name-testid="sales-receipt-new-customer" create-label="customer" placeholder="Search or type to add new…"
            />
          </label>
          <label class="space-y-1 text-sm">Sales receipt #
            <input v-model="number" maxlength="40" placeholder="Assigned on save" :class="field">
          </label>
          <label class="space-y-1 text-sm">Date
            <input v-model="date" type="date" required :class="field">
          </label>
          <label class="space-y-1 text-sm">Deposit to
            <UiAccountCombo v-model="deposit" required :class="field"
              :options="comboOptions(bankAccounts, (row) => ({ value: row.id, label: `${row.code} · ${row.name}` }), { value: null, label: 'Select an account', disabled: true })" placeholder="Search accounts…"
            />
          </label>
          <label class="space-y-1 text-sm">Payment method
            <select v-model="method" :class="field"><option :value="null">None</option>
              <option v-for="row in methods" :key="row.id" :value="row.id">{{ row.name }}</option>
            </select>
          </label>
          <label class="space-y-1 text-sm">Reference
            <input v-model="reference" maxlength="100" :class="field">
          </label>
        </div>
        <label class="block space-y-1 text-sm">Memo<textarea v-model="memo" rows="2" :class="field" /></label>
        <div class="space-y-3">
          <SalesLineTable :company="slug" layout="sales-receipt-lines" @add-line="lines.push(newLine())">
            <thead role="rowgroup" class="bg-muted">
              <tr role="row">
                <SalesLineHeading column="item">Item</SalesLineHeading>
                <th scope="col" role="columnheader" data-col-flex>Description</th>
                <SalesLineHeading column="account">Account</SalesLineHeading>
                <SalesLineHeading column="qty" numeric>Qty</SalesLineHeading>
                <SalesLineHeading column="unit-price" numeric>Unit price</SalesLineHeading>
                <SalesLineHeading column="discount" numeric>Disc %</SalesLineHeading>
                <SalesLineHeading column="tax">Tax</SalesLineHeading>
                <SalesLineHeading column="amount" numeric>Amount</SalesLineHeading>
                <th scope="col" role="columnheader" class="sales-col-actions"><span class="sr-only">Line actions</span></th>
              </tr>
            </thead>
            <tbody v-for="(line, index) in lines" :key="line.key" role="rowgroup">
              <tr role="row" class="sales-line-primary" data-line-row>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Item</span>
                    <UiItemCombo v-model="line.item_id" data-testid="sales-receipt-line-item" :class="field" @change="chooseItem(line, index)"
                      :options="comboOptions(selectableItems, (item) => ({ value: item.id, label: item.name }), { value: null, label: 'No item' })" placeholder="Search items…"
                    />
                  </label>
                </td>
                <td role="cell" data-line-description>
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Description</span>
                    <input v-model="line.description" :class="field">
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Income account</span>
                    <UiAccountCombo v-model="line.account_id" :class="field"
                      :options="comboOptions(incomeAccounts, (account) => ({ value: account.id, label: `${account.code} · ${account.name}` }), { value: null, label: 'Select an account', disabled: true })" placeholder="Search accounts…"
                    />
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Quantity</span>
                    <input v-model="line.quantity" inputmode="decimal" :class="field" class="text-right tabular-nums">
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Unit price</span>
                    <input v-model="line.unit_price" inputmode="decimal" :class="field" class="text-right tabular-nums">
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Disc %</span>
                    <input aria-label="Disc %" v-model="line.discount" inputmode="decimal" :class="field" @input="line.fixedDiscount = 0">
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Tax</span>
                    <UiCombo v-model="line.tax_code_id" data-testid="sales-receipt-line-tax" :class="field"
                      :options="comboOptions(taxes, (tax) => ({ value: tax.id, label: `${tax.code} · ${tax.rate}%` }), { value: null, label: 'None' })" placeholder="Search tax codes…"
                    />
                  </label>
                  <details v-if="taxes.length > 1 || line.secondary_tax_code_id" class="mt-1 text-xs">
                    <summary class="cursor-pointer text-muted-foreground">Tax details</summary>
                    <div class="mt-1 space-y-2">
                      <label class="block min-w-0 text-xs">Secondary tax<UiCombo v-model="line.secondary_tax_code_id" data-testid="sales-receipt-line-secondary-tax" :class="field"
                        :options="comboOptions(taxes, (tax) => ({ value: tax.id, label: `${tax.code} · ${tax.rate}%` }), { value: null, label: 'None' })" placeholder="Search tax codes…"
                      /></label>
                    </div>
                  </details>
                </td>
                <td role="cell" class="whitespace-nowrap text-right"><output class="text-sm tabular-nums" aria-label="Line total">{{ formatCents(estimate(line) ?? 0) }}</output></td>
                <td role="cell" class="text-right"><button v-if="lines.length > 1" type="button" class="ui-button ui-button-ghost ui-button-icon ui-button-sm" @click="lines.splice(index, 1)" tabindex="-1" aria-label="Remove line"><UiIcon name="x-mark" /></button></td>
              </tr>
              <tr role="row" class="sales-line-details">
                <td role="cell" colspan="9">
                  <div class="grid gap-2 sm:grid-cols-3">
                    <label v-if="companyFeatures.enabled('features_classes')" class="block min-w-0 text-xs text-muted-foreground">Class
                      <select v-model.number="line.class_id" :class="field">
                        <option :value="null">None</option>
                        <option v-for="option in classes" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                    </label>
                    <label v-if="companyFeatures.enabled('features_locations')" class="block min-w-0 text-xs text-muted-foreground">Location
                      <select v-model.number="line.location_id" :class="field">
                        <option :value="null">None</option>
                        <option v-for="option in locations" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                    </label>
                    <label class="block min-w-0 text-xs text-muted-foreground">Fund<select v-model.number="line.fund_id" :class="field">
                      <option :value="null">None</option><option v-for="option in funds" :key="option.id" :value="option.id">{{ option.name }}</option>
                    </select></label>
                  </div>
                </td>
              </tr>
            </tbody>
          </SalesLineTable>
          <div class="sales-totals flex flex-wrap items-center justify-between gap-3">
            <button type="button" :class="button" @click="lines.push(newLine())">Add line</button>
            <p class="font-semibold tabular-nums">Total {{ formatCents(total) }}</p>
          </div>
        </div>
        <div class="flex flex-wrap gap-2">
          <button type="submit" :class="button">{{ receipt?.status === 'posted' ? 'Save changes' : 'Save draft' }}</button>
          <button v-if="receipt?.status !== 'posted'" type="button" class="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground" @click="save(true)">Save and post</button>
          <RouterLink :to="receipt ? { name: 'sales-receipts-show', params: { ...params, id: receipt.id } } : { name: 'sales-receipts', params }" :class="button">Cancel</RouterLink>
        </div>
      </fieldset>
    </form>

    <section v-else-if="receipt" class="mt-5 space-y-4">
      <dl class="grid grid-cols-2 gap-4 text-sm md:grid-cols-4">
        <div><dt class="text-muted-foreground">Total</dt><dd class="whitespace-nowrap font-mono text-lg">{{ formatCents(receipt.total_cents) }}</dd></div>
        <div><dt class="text-muted-foreground">Method</dt><dd>{{ receipt.payment_method_name || '—' }}</dd></div>
        <div><dt class="text-muted-foreground">Reference</dt><dd>{{ receipt.reference || '—' }}</dd></div>
        <div><dt class="text-muted-foreground">Status</dt><dd><UiBadge :tone="receipt.status === 'draft' ? 'warning' : receipt.status === 'posted' ? 'positive' : 'neutral'">{{ documentStatusLabel(receipt.status) }}</UiBadge></dd></div>
      </dl>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted"><tr>
            <th>Description</th><th>Account</th><th class="text-right">Qty</th>
            <th class="whitespace-nowrap text-right">Unit price</th><th>Tax</th><th class="text-right">Amount</th>
          </tr></thead>
          <tbody><tr v-for="line in receipt.lines" :key="line.id" class="border-t border-border" data-testid="sales-receipt-show-line">
            <td>{{ line.description || 'Sale' }}</td>
            <td class="text-muted-foreground">{{ line.account_label || '—' }}</td>
            <td class="whitespace-nowrap text-right font-mono">{{ line.quantity }}</td>
            <td class="whitespace-nowrap text-right font-mono">{{ formatCents(line.unit_price_cents) }}</td>
            <td class="text-muted-foreground">
              {{ line.tax_label || (line.line_tax_cents ? formatCents(line.line_tax_cents) : '—') }}
              <span v-if="line.secondary_tax_label || line.secondary_tax_cents" class="block">{{ line.secondary_tax_label || formatCents(line.secondary_tax_cents ?? 0) }}</span>
            </td>
            <td class="whitespace-nowrap text-right font-mono">{{ formatCents(line.line_total_cents) }}</td>
          </tr></tbody>
          <tfoot class="bg-muted">
            <tr><th scope="row" colspan="5" class="text-right">Subtotal</th><td class="whitespace-nowrap text-right font-mono">{{ formatCents(receipt.subtotal_cents) }}</td></tr>
            <tr><th scope="row" colspan="5" class="text-right">Tax</th><td class="whitespace-nowrap text-right font-mono">{{ formatCents(receipt.tax_cents) }}</td></tr>
            <tr><th scope="row" colspan="5" class="text-right">Total</th><td class="whitespace-nowrap text-right font-mono font-semibold">{{ formatCents(receipt.total_cents) }} {{ receipt.currency_code }}</td></tr>
          </tfoot>
        </table>
      </div>
      <p v-if="receipt.memo" class="whitespace-pre-wrap text-sm text-muted-foreground">{{ receipt.memo }}</p>

      <UiModal v-if="confirming" :open="true" :label="confirming === 'void' ? 'Void sales receipt' : 'Delete draft sales receipt'" class="max-w-md" @close="confirming = null">
        <div class="space-y-4 p-5 text-sm sm:p-6">
        <p>{{ confirming === 'void' ? 'Void this sales receipt and reverse its posting?' : 'Delete this draft sales receipt?' }}</p>
        <div class="flex gap-2">
          <button type="button" :class="button" :disabled="busy" @click="act(confirming)">{{ confirming === 'void' ? 'Confirm void' : 'Confirm delete' }}</button>
          <button type="button" :class="button" :disabled="busy" @click="confirming = null">Cancel</button>
        </div>
      </div>
      </UiModal>
      <AttachmentsPanel :slug="slug" document-type="sales_receipt" :document-id="receipt.id" />
    </section>
  </AppShell>
</template>
