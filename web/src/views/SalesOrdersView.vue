<script setup lang="ts">
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import SalesLineTable from '@/documents/SalesLineTable.vue'
import SalesLineHeading from '@/documents/SalesLineHeading.vue'
import { documentStatusLabel } from '@/format'
import UiRowActions from '@/components/ui/UiRowActions.vue'
import UiPagination from '@/components/ui/UiPagination.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import "@/styles/sales.css"
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import UiCombo from '@/components/ui/UiCombo.vue'
import UiContactCombo from '@/components/ui/UiContactCombo'
import UiItemCombo from '@/components/ui/UiItemCombo'
import { comboOptions } from '@/components/ui/comboOptions'
import { usableDefaultTaxCodeId } from '@/documents/taxDefaults'
import { formAccountOptions, type FormAccountOption, formReferenceOptions, formContactOptions, type FormContactOption } from '@/reference/api'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
} from '@/accounting/api'
import { contactsApi, type ContactRecord, type ContactsApi } from '@/contacts/api'
import { lineSubtotalCents, parseQuantityToScaledUnits } from '@/documents/api'
import { applyCatalogItem, type CatalogSalesItem } from '@/documents/salesLineDefaults'
import { lineAdjustmentCents, taxCentsFromPercent } from '@/documents/salesTax'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import { type InventoryApi } from '@/inventory/api'
import {
  type CatalogItemRow,
  type ClassificationRow,
  type LocationRow,
  type PaymentTermRow,
  type ReferenceListsApi,
  type TaxCodeRow,
} from '@/reference/api'
import {
  SalesOrdersApiError,
  salesOrdersApi,
  type FulfillmentLine,
  type SalesOrderDetail,
  type SalesOrderLine,
  type SalesOrderLineInput,
  type SalesOrderSummary,
  type SalesOrderWritePayload,
  type SalesOrdersApi,
} from '@/salesOrders/api'
import AppShell from '@/components/AppShell.vue'
import { useCompanyFeatures } from '@/companies/features'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'

const props = defineProps<{
  api?: SalesOrdersApi
  contacts?: Pick<ContactsApi, 'listContacts'>
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  catalog?: Pick<InventoryApi, 'listAllItems'>
  lists?: Pick<ReferenceListsApi, 'get'>
  locks?: EditLocksApi
}>()

const api = props.api ?? salesOrdersApi
const directory = props.contacts ?? contactsApi
const reference = props.lists ?? formReferenceOptions('sales-orders', () => route.params.id)
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => String(route.params.company ?? ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const routeID = computed(() => {
  const parsed = Number.parseInt(String(route.params.id ?? ''), 10)
  return Number.isFinite(parsed) ? parsed : 0
})
const isCreate = computed(() => route.name === 'sales-orders-create')
const isEdit = computed(() => route.name === 'sales-orders-edit')
const isShow = computed(() => route.name === 'sales-orders-show')
const isForm = computed(() => isCreate.value || isEdit.value)

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('documentUnexpectedError')
  },
})

interface LineDraft {
  key: number
  item_id: number | null
  account_id: number | null
  description: string
  service_date: string
  quantity: string
  unit_price: string
  discount_pct: string
  tax_code_id: number | null
  secondary_tax_code_id: number | null
  class_id: number | null
  location_id: number | null
  fund_id: number | null
}

let nextLineKey = 0

function blankLine(): LineDraft {
  nextLineKey += 1
  return {
    key: nextLineKey,
    item_id: null,
    account_id: null,
    description: '',
    service_date: '',
    quantity: '1',
    unit_price: '',
    discount_pct: '',
    tax_code_id: null,
    secondary_tax_code_id: null,
    class_id: null,
    location_id: null,
    fund_id: null,
  }
}

const orders = ref<SalesOrderSummary[]>([])
const current = ref<SalesOrderDetail | null>(null)
const customers = ref<FormContactOption[]>([])
const employees = ref<FormContactOption[]>([])
const accounts = ref<FormAccountOption[]>([])
const catalogItems = ref<CatalogSalesItem[]>([])
const taxCodes = ref<TaxCodeRow[]>([])
const terms = ref<PaymentTermRow[]>([])
const classes = ref<ClassificationRow[]>([])
const locations = ref<LocationRow[]>([])
const loading = ref(true)
const busy = ref(false)
const errorText = ref('')
const loadError = ref('')
const statusText = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : 'all')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)

const formCustomer = ref<number | null>(null)
const formNewCustomer = ref('')
const formNumber = ref('')
const formDate = ref(todayDateString())
const formExpected = ref('')
const formTerms = ref<number | null>(null)
const formSalesRep = ref<number | null>(null)
const formMemo = ref('')
const formMessage = ref('')
const formCustomerPO = ref('')
const formShipDate = ref('')
const formShipVia = ref('')
const formFob = ref('')
const formTrackingNo = ref('')
const formLines = ref<LineDraft[]>([blankLine()])
const formError = ref('')

const fulfilling = ref(false)
const fulfillQty = ref<Record<number, string>>({})
const fulfillingBusy = ref(false)

const selectableAccounts = computed(() =>
  [...accounts.value].sort((a, b) =>
    a.code.localeCompare(b.code, undefined, { numeric: true }) || a.name.localeCompare(b.name)),
)
const visibleOrders = computed(() => orders.value)

function describe(err: unknown): string {
  if (err instanceof SalesOrdersApiError) {
    if (err.status === 0) {
      return t('documentNetworkError')
    }
    return err.message || t('documentUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('documentUnexpectedError')
}

async function perform(fn: () => Promise<void>): Promise<boolean> {
  if (busy.value) {
    return false
  }
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    await fn()
    return true
  } catch (err) {
    errorText.value = describe(err)
    return false
  } finally {
    busy.value = false
  }
}

function statusLabel(status: string): string {
  switch (status) {
    case 'open':
      return t('salesOrdersStatusOpen')
    case 'partial':
      return t('salesOrdersStatusPartial')
    case 'closed':
      return t('salesOrdersStatusClosed')
    case 'cancelled':
      return t('salesOrdersStatusCancelled')
    default:
      return status
  }
}

function statusClass(status: string): string {
  switch (status) {
    case 'partial':
      return 'bg-positive-bg text-positive'
    case 'closed':
      return 'bg-muted text-foreground'
    case 'cancelled':
      return 'bg-danger-bg text-destructive'
    default:
      return 'border border-border bg-card text-muted-foreground'
  }
}

function accountLabel(id: number | null): string {
  const account = accounts.value.find((row) => row.id === id)
  return account ? `${account.code} — ${account.name}` : '—'
}

function codeRate(id: number | null): string {
  return id ? taxCodes.value.find((code) => code.id === id)?.rate ?? '' : ''
}

function lineAmounts(line: LineDraft): { subtotal: number; tax: number; total: number; valid: boolean } {
  const unit = line.unit_price.trim() === '' ? null : parseDecimalToCents(line.unit_price)
  const quantity = parseQuantityToScaledUnits(line.quantity)
  if (unit === null || quantity === null) {
    return { subtotal: 0, tax: 0, total: 0, valid: false }
  }
  const gross = lineSubtotalCents(unit, line.quantity)
  const adjusted = gross === null ? null : lineAdjustmentCents(gross, line.discount_pct, '')
  if (adjusted === null) {
    return { subtotal: 0, tax: 0, total: 0, valid: false }
  }
  const primary = line.tax_code_id ? taxCentsFromPercent(adjusted.subtotal, codeRate(line.tax_code_id)) : 0
  const secondary = line.secondary_tax_code_id ? taxCentsFromPercent(adjusted.subtotal, codeRate(line.secondary_tax_code_id)) : 0
  if (primary === null || secondary === null) {
    return { subtotal: adjusted.subtotal, tax: 0, total: adjusted.subtotal, valid: false }
  }
  return {
    subtotal: adjusted.subtotal,
    tax: primary + secondary,
    total: adjusted.subtotal + primary + secondary,
    valid: quantity > 0,
  }
}

const formTotals = computed(() => {
  let subtotal = 0
  let tax = 0
  let valid = true
  for (const line of formLines.value) {
    const amount = lineAmounts(line)
    if (!amount.valid) {
      valid = false
      continue
    }
    subtotal += amount.subtotal
    tax += amount.tax
  }
  return { subtotal, tax, total: subtotal + tax, valid }
})

function trimQty(raw: string): string {
  const text = raw.includes('.') ? raw.replace(/0+$/, '').replace(/\.$/, '') : raw
  return text === '' ? '0' : text
}

async function loadContacts(): Promise<FormContactOption[]> {
  if (!props.contacts) return formContactOptions(slug.value, 'sales-orders', route.params.id)
  const items: ContactRecord[] = []
  const seen = new Set<number>()
  let after: number | undefined
  for (let page = 0; page < 100; page += 1) {
    const result = await directory.listContacts(slug.value, {
      active: true,
      limit: 100,
      ...(after === undefined ? {} : { after }),
    })
    for (const contact of result.items) {
      if (!seen.has(contact.id)) {
        seen.add(contact.id)
        items.push(contact)
      }
    }
    if (result.next_after === null || result.next_after === undefined) {
      break
    }
    after = result.next_after
  }
  return items
}

async function loadDirectory(): Promise<void> {
  const [contactList, accountList, itemList, taxList, termList, classList, locationList] = await Promise.all([
    loadContacts(),
    (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'sales-orders', route.params.id)),
    (props.catalog
      ? props.catalog.listAllItems(slug.value).then((rows) => rows.filter((item) => item.active))
      : reference.get<CatalogItemRow>(slug.value, 'items').then((result) => result.items)
    ),
    reference.get<TaxCodeRow>(slug.value, 'tax-codes'),
    reference.get<PaymentTermRow>(slug.value, 'payment-terms'),
    reference.get<ClassificationRow>(slug.value, 'classifications'),
    reference.get<LocationRow>(slug.value, 'locations'),
  ])
  customers.value = contactList.filter((contact) => contact.is_customer && (contact.active || !props.contacts))
  employees.value = contactList.filter((contact) => contact.is_employee && (contact.active || !props.contacts))
  accounts.value = accountList
  catalogItems.value = itemList
    .map((item) => ({
      id: item.id,
      name: item.name,
      description: item.description,
      income_account_id: item.income_account_id,
      default_price_cents: item.default_price_cents,
      default_tax_code_id: item.default_tax_code_id,
      default_secondary_tax_code_id: item.default_secondary_tax_code_id,
      track_inventory: item.track_inventory,
    }))
  taxCodes.value = taxList.items.filter((code) =>
    !props.lists || (code.is_active && (code.applies_to === '' || code.applies_to === 'both' || code.applies_to === 'sale_only')))
  terms.value = termList.items.filter((term) => !props.lists || term.is_active)
  classes.value = classList.items.filter((row) => !props.lists || row.is_active)
  locations.value = locationList.items.filter((row) => !props.lists || row.is_active)
}

function salesOrderQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(statusFilter.value !== 'all' ? { status: statusFilter.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

function applySalesOrderFilters(): void {
  listPage.value = 1
  void router.replace({ query: salesOrderQuery() })
  void refreshList()
}

function changeSalesOrderPage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: salesOrderQuery() })
  void refreshList()
}

async function refreshList(): Promise<void> {
  await perform(async () => {
    const page = await api.listSalesOrders(slug.value, {
      search: search.value,
      status: statusFilter.value,
      page: listPage.value,
      per_page: 25,
    })
    orders.value = page.items
    listMeta.value = page.meta ?? null
  })
}

async function loadRoute(): Promise<void> {
  loading.value = true
  errorText.value = ''
  statusText.value = ''
  loadError.value = ''
  formError.value = ''
  await lock.release()
  current.value = null
  fulfilling.value = false
  fulfillQty.value = {}
  if (isCreate.value) {
    try {
      await loadDirectory()
      resetForm()
    } catch (err) {
      loadError.value = describe(err)
    }
    loading.value = false
    return
  }
  if (isEdit.value || isShow.value) {
    if (!routeID.value) {
      loadError.value = t('salesOrdersLoadFailed')
      loading.value = false
      return
    }
    try {
      await loadDirectory()
      const detail = await api.getSalesOrder(slug.value, routeID.value)
      current.value = detail
      if (isEdit.value) {
        if (detail.status !== 'open') {
          errorText.value = t('salesOrdersActionFailed')
        } else {
          populateForm(detail)
          await lock.begin(slug.value, 'sales_orders', detail.record_id)
        }
      }
    } catch (err) {
      loadError.value = describe(err)
    }
    loading.value = false
    return
  }
  try {
    await loadDirectory()
  } catch {
    // The list still works without optional reference data.
  }
  await refreshList()
  loading.value = false
}

watch(() => route.fullPath, () => { void loadRoute() }, { immediate: true })

function resetForm(): void {
  formCustomer.value = null
  formNewCustomer.value = ''
  formNumber.value = ''
  formDate.value = todayDateString()
  formExpected.value = ''
  formTerms.value = null
  formSalesRep.value = null
  formMemo.value = ''
  formMessage.value = ''
  formCustomerPO.value = ''
  formShipDate.value = ''
  formShipVia.value = ''
  formFob.value = ''
  formTrackingNo.value = ''
  formLines.value = [blankLine()]
  formError.value = ''
}

function lineToDraft(line: SalesOrderLine): LineDraft {
  nextLineKey += 1
  return {
    key: nextLineKey,
    item_id: line.item_id || null,
    account_id: line.account_id || null,
    description: line.description,
    service_date: line.service_date ?? '',
    quantity: trimQty(line.quantity),
    unit_price: centsToDecimalString(line.unit_price_cents),
    discount_pct: line.line_discount_pct ? trimQty(line.line_discount_pct) : '',
    tax_code_id: line.tax_code_id || null,
    secondary_tax_code_id: line.secondary_tax_code_id || null,
    class_id: line.class_id || null,
    location_id: line.location_id || null,
    fund_id: line.fund_id || null,
  }
}

function populateForm(detail: SalesOrderDetail): void {
  formCustomer.value = detail.contact_id
  formNewCustomer.value = ''
  formNumber.value = detail.order_no
  formDate.value = detail.order_date
  formExpected.value = detail.expected_date || ''
  formTerms.value = detail.terms_id || null
  formSalesRep.value = detail.sales_rep_id || null
  formMemo.value = detail.memo
  formMessage.value = detail.customer_message
  formCustomerPO.value = detail.customer_po ?? ''
  formShipDate.value = detail.ship_date ?? ''
  formShipVia.value = detail.ship_via ?? ''
  formFob.value = detail.fob ?? ''
  formTrackingNo.value = detail.tracking_no ?? ''
  formLines.value = detail.lines.length ? detail.lines.map(lineToDraft) : [blankLine()]
  formError.value = ''
}

function chooseCustomer(): void {
  const selected = customers.value.find((row) => row.id === formCustomer.value)
  if (selected?.default_terms_id) formTerms.value = selected.default_terms_id
  const defaultTax = usableDefaultTaxCodeId(selected?.default_tax_code_id, taxCodes.value, 'sale_only')
  if (!defaultTax) return
  for (const line of formLines.value) {
    if (!line.tax_code_id) line.tax_code_id = defaultTax
  }
}

function onAccount(line: LineDraft): void {
  if (line.tax_code_id) return
  const account = accounts.value.find((row) => row.id === line.account_id)
  line.tax_code_id = usableDefaultTaxCodeId(account?.default_tax_code_id, taxCodes.value, 'sale_only')
}

function onItem(line: LineDraft): void {
  const item = catalogItems.value.find((row) => row.id === line.item_id)
  if (!item) {
    return
  }
  Object.assign(line, applyCatalogItem(line, item, centsToDecimalString, taxCodes.value))
}

function addLine(): void {
  formLines.value = [...formLines.value, blankLine()]
}

function removeLine(index: number): void {
  if (formLines.value.length <= 1) {
    return
  }
  formLines.value = formLines.value.filter((_, position) => position !== index)
}

function buildPayload(): SalesOrderWritePayload | null {
  formError.value = ''
  if (!formCustomer.value && !formNewCustomer.value.trim()) {
    formError.value = t('salesOrdersRequiredCustomer')
    return null
  }
  const date = formDate.value.trim()
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) {
    formError.value = t('salesOrdersRequiredDate')
    return null
  }
  const expected = formExpected.value.trim()
  if (expected !== '' && !/^\d{4}-\d{2}-\d{2}$/.test(expected)) {
    formError.value = t('salesOrdersRequiredDate')
    return null
  }
  const lines: SalesOrderLineInput[] = []
  for (const line of formLines.value) {
    if (!line.account_id) {
      formError.value = t('salesOrdersRequiredLines')
      return null
    }
    const price = parseDecimalToCents(line.unit_price)
    if (price === null) {
      formError.value = t('salesOrdersInvalidAmount')
      return null
    }
    if (!lineAmounts(line).valid) {
      formError.value = t('salesOrdersInvalidQuantity')
      return null
    }
    const row: SalesOrderLineInput = {
      account_id: line.account_id,
      description: line.description.trim(),
      quantity: line.quantity.trim() || '1',
      unit_price_cents: price,
    }
    if (line.service_date.trim()) {
      row.service_date = line.service_date.trim()
    }
    if (line.item_id) {
      row.item_id = line.item_id
    }
    if (line.tax_code_id) {
      row.tax_code_id = line.tax_code_id
    }
    if (line.secondary_tax_code_id) {
      row.secondary_tax_code_id = line.secondary_tax_code_id
    }
    if (line.class_id) {
      row.class_id = line.class_id
    }
    if (line.location_id) {
      row.location_id = line.location_id
    }
    if (line.fund_id) {
      row.fund_id = line.fund_id
    }
    if (line.discount_pct.trim()) {
      row.line_discount_pct = line.discount_pct.trim()
    }
    lines.push(row)
  }
  const payload: SalesOrderWritePayload = {
    contact_id: formCustomer.value ?? 0,
    ...(formNewCustomer.value.trim() ? { new_contact_name: formNewCustomer.value.trim() } : {}),
    order_date: date,
    memo: formMemo.value.trim(),
    customer_message: formMessage.value.trim(),
    customer_po: formCustomerPO.value.trim(),
    ship_date: formShipDate.value.trim(),
    ship_via: formShipVia.value.trim(),
    fob: formFob.value.trim(),
    tracking_no: formTrackingNo.value.trim(),
    lines,
  }
  if (formNumber.value.trim()) {
    payload.order_no = formNumber.value.trim()
  }
  if (expected) {
    payload.expected_date = expected
  }
  if (formTerms.value) {
    payload.terms_id = formTerms.value
  }
  if (formSalesRep.value) {
    payload.sales_rep_id = formSalesRep.value
  }
  return payload
}

async function save(): Promise<void> {
  if (loading.value || loadError.value) return
  if (busy.value || lock.blocked.value) {
    return
  }
  const payload = buildPayload()
  if (!payload) {
    return
  }
  const editing = current.value
  await perform(async () => {
    const saved = isEdit.value && editing
      ? await api.updateSalesOrder(slug.value, editing.id, payload, lock.credentials.value)
      : await api.createSalesOrder(slug.value, payload)
    statusText.value = t('salesOrdersSaved', { no: saved.order_no })
    await router.push({ name: 'sales-orders-show', params: { company: slug.value, id: saved.id } })
  })
}

async function withActionLease(recordId: string | undefined, run: () => Promise<void>): Promise<void> {
  if (recordId) {
    const claimed = await lock.begin(slug.value, 'sales_orders', recordId)
    if (!claimed) {
      errorText.value = lock.message.value
      return
    }
  }
  try {
    await run()
  } finally {
    await lock.release()
  }
}

function startFulfill(): void {
  if (!current.value) {
    return
  }
  const quantities: Record<number, string> = {}
  for (const line of current.value.lines) {
    const back = Number(trimQty(line.qty_backordered))
    if (Number.isFinite(back) && back > 0) {
      quantities[line.id] = trimQty(line.qty_backordered)
    }
  }
  fulfillQty.value = quantities
  fulfilling.value = true
}

async function fulfill(): Promise<void> {
  const order = current.value
  if (!order) {
    return
  }
  const lines: FulfillmentLine[] = []
  for (const [rawId, rawQuantity] of Object.entries(fulfillQty.value)) {
    const quantity = rawQuantity.trim()
    if (quantity === '') {
      continue
    }
    const scaled = parseQuantityToScaledUnits(quantity)
    if (scaled === null || scaled <= 0) {
      continue
    }
    lines.push({ line_id: Number(rawId), quantity })
  }
  if (lines.length === 0) {
    errorText.value = t('salesOrdersFulfillSelectLine')
    return
  }
  const before = new Set(order.invoices.map((invoice) => invoice.id))
  fulfillingBusy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    await withActionLease(order.record_id, async () => {
      const saved = await api.fulfillSalesOrder(slug.value, order.id, lines, lock.credentials.value)
      current.value = saved
      fulfilling.value = false
      fulfillQty.value = {}
      const created = saved.invoices.find((invoice) => !before.has(invoice.id))
      statusText.value = t('salesOrdersFulfilled', { no: created?.invoice_no ?? '' })
    })
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    fulfillingBusy.value = false
  }
}

async function cancelOrder(): Promise<void> {
  const order = current.value
  if (!order || !window.confirm(t('salesOrdersConfirmCancel'))) {
    return
  }
  await withActionLease(order.record_id, async () => {
    await perform(async () => {
      current.value = await api.cancelSalesOrder(slug.value, order.id, lock.credentials.value)
      statusText.value = t('salesOrdersCancelled')
    })
  })
}

async function deleteOrder(): Promise<void> {
  const order = current.value
  if (!order || !window.confirm(t('salesOrdersConfirmDelete'))) {
    return
  }
  await withActionLease(order.record_id, async () => {
    await perform(async () => {
      await api.deleteSalesOrder(slug.value, order.id, lock.credentials.value)
      await router.push({ name: 'sales-orders', params: { company: slug.value } })
    })
  })
}
const { scheduleSearch, searchNow } = useSalesListSearch(applySalesOrderFilters)
</script>

<template>
  <AppShell>
    <RouterLink v-if="isForm || isShow" :to="{ name: 'sales-orders', params: { company: slug } }" class="text-sm text-primary hover:underline">
          {{ t('salesOrdersTitle') }}
        </RouterLink>
    <UiPageHeader :title="isCreate ? t('salesOrdersCreateHeading') : isEdit ? t('salesOrdersEditHeading') : isShow ? (current ? `Sales Order ${current.order_no}` : t('salesOrdersTitle')) : t('salesOrdersTitle')" :description="!isForm && !isShow ? t('salesOrdersIntro') : undefined">
      <RouterLink
        v-if="!isForm && !isShow"
        :to="{ name: 'sales-orders-create', params: { company: slug } }"
        class="ui-button ui-button-primary"
        data-testid="new-sales-order"
      ><UiIcon name="plus" /> {{ t('salesOrdersNew') }}</RouterLink>
      <div v-if="isShow && current" class="flex flex-wrap items-center gap-2">
        <span class="inline-flex rounded-full px-2 py-0.5 text-xs" :class="statusClass(current.status)" data-testid="sales-order-show-status">{{ statusLabel(current.status) }}</span>
        <DocumentPrintButton :company="slug" :path="`sales-orders/${current.id}/print`" :label="t('salesOrdersPrint')" />
        <button v-if="current.status === 'open' || current.status === 'partial'" type="button" class="ui-button ui-button-primary" data-testid="sales-order-fulfill" @click="startFulfill">{{ t('salesOrdersCreateInvoice') }}</button>
        <UiRowActions v-if="current.status === 'open' || current.status === 'partial'" label="Actions" text="Actions" testid="sales-order-actions-menu">
          <RouterLink v-if="current.status === 'open'" :to="{ name: 'sales-orders-edit', params: { company: slug, id: current.id } }" class="ui-menu-item" data-testid="sales-order-edit">{{ t('salesOrdersEdit') }}</RouterLink>
          <button v-if="current.status === 'open' || current.status === 'partial'" type="button" class="ui-menu-item" data-testid="sales-order-cancel" @click="cancelOrder">{{ t('salesOrdersCancelOrder') }}</button>
          <button v-if="current.status === 'open' && current.invoices.length === 0" type="button" class="ui-menu-item" data-testid="sales-order-delete" @click="deleteOrder">{{ t('salesOrdersDelete') }}</button>
        </UiRowActions>
      </div>
    </UiPageHeader>

    <Notice v-if="loadError" kind="error" :message="loadError" class="mt-4" />
    <Notice v-if="errorText" kind="error" :message="errorText" class="mt-4" />
    <Notice v-if="statusText" kind="status" :message="statusText" class="mt-4" />
    <p v-if="loading" class="mt-5 text-sm text-muted-foreground" role="status">{{ t('salesOrdersLoading') }}</p>

    <section v-else-if="!isForm && !isShow" class="mt-5">
      <form class="mt-4 flex flex-col gap-3 sm:flex-row" @submit.prevent="searchNow">
        <input v-model="search" type="search" :placeholder="t('salesOrdersSearch')" class="ui-field px-3 py-2 text-sm sm:max-w-md" data-testid="sales-order-search" @input="scheduleSearch">
        <select v-model="statusFilter" class="rounded-md border border-border bg-card px-3 py-2 text-sm" data-testid="sales-order-status-filter" @change="searchNow">
          <option value="all">{{ t('salesOrdersAllStatuses') }}</option>
          <option value="open">{{ t('salesOrdersStatusOpen') }}</option>
          <option value="partial">{{ t('salesOrdersStatusPartial') }}</option>
          <option value="closed">{{ t('salesOrdersStatusClosed') }}</option>
          <option value="cancelled">{{ t('salesOrdersStatusCancelled') }}</option>
        </select>
        <button type="submit" class="ui-button ui-button-outline">Search</button>
      </form>

      <p v-if="visibleOrders.length === 0" class="mt-6 text-sm text-muted-foreground">{{ t('salesOrdersEmpty') }}</p>
      <div v-else class="mt-4 ui-card overflow-x-auto sales-card-list">
        <table role="table" class="ui-table" data-testid="sales-order-table">
          <thead role="rowgroup" class="bg-muted"><tr role="row">
            <th role="columnheader" class="px-4 py-2 text-left">{{ t('salesOrdersColDate') }}</th>
            <th role="columnheader" class="px-4 py-2 text-left">{{ t('salesOrdersColNumber') }}</th>
            <th role="columnheader" class="px-4 py-2 text-left">{{ t('salesOrdersColCustomer') }}</th>
            <th role="columnheader" class="px-4 py-2 text-left">{{ t('salesOrdersColExpected') }}</th>
            <th role="columnheader" class="px-4 py-2 text-right">{{ t('salesOrdersColTotal') }}</th>
            <th role="columnheader" class="px-4 py-2 text-left">{{ t('salesOrdersColStatus') }}</th>
          </tr></thead>
          <tbody role="rowgroup" class="divide-y divide-border">
            <tr role="row" v-for="order in visibleOrders" :key="order.id" :data-testid="`sales-order-row-${order.id}`">
              <td role="cell" data-card="detail" class="px-4 py-2 whitespace-nowrap">{{ order.order_date }}</td>
              <td role="cell" data-card="title" class="px-4 py-2 font-mono">
                <RouterLink :to="{ name: 'sales-orders-show', params: { company: slug, id: order.id } }" class="underline whitespace-nowrap">{{ order.order_no }}</RouterLink>
              </td>
              <td role="cell" data-card="detail" class="px-4 py-2">{{ order.contact_name }}</td>
              <td role="cell" data-card="secondary" class="px-4 py-2 whitespace-nowrap">{{ order.expected_date || '—' }}</td>
              <td role="cell" data-card="amount" class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(order.total_cents) }}</td>
              <td role="cell" data-card="badge" class="px-4 py-2">
                <UiBadge :data-testid="`sales-order-status-${order.id}`" :tone="order.status === 'partial' ? 'warning' : order.status === 'closed' ? 'positive' : order.status === 'open' ? 'info' : 'neutral'">{{ statusLabel(order.status) }}</UiBadge>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="busy" data-testid="sales-order-pagination" previous-testid="sales-order-previous" next-testid="sales-order-next"
        @change="changeSalesOrderPage"
      />
    </section>

    <section v-else-if="isForm" class="mt-5">
      <Notice v-if="formError" kind="error" :message="formError" class="mb-3" />
      <Notice v-if="lock.message.value" kind="error" :message="lock.message.value" class="mb-3" />
      <form class="space-y-5" data-testid="sales-order-form" @submit.prevent="save">
        <fieldset :disabled="busy || lock.blocked.value" class="min-w-0 space-y-5">
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersCustomer') }}</span>
              <UiContactCombo v-model="formCustomer" @change="chooseCustomer" class="ui-field px-3 py-2" data-testid="sales-order-customer"
                :options="comboOptions(customers, (customer) => ({ value: customer.id, label: customer.display_name }), { value: null, label: t('salesOrdersCustomerPlaceholder') })" v-model:new-name="formNewCustomer" new-name-testid="sales-order-new-customer" create-label="customer" placeholder="Search or type to add a new customer…"
              />
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersNumber') }}</span>
              <input v-model="formNumber" class="ui-field px-3 py-2" data-testid="sales-order-number">
              <span class="mt-1 block text-xs text-muted-foreground">{{ t('salesOrdersNumberHint') }}</span>
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersDate') }}</span>
              <input v-model="formDate" type="date" class="ui-field px-3 py-2" data-testid="sales-order-date">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersExpected') }}</span>
              <input v-model="formExpected" type="date" class="ui-field px-3 py-2" data-testid="sales-order-expected">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersTerms') }}</span>
              <select v-model="formTerms" class="ui-field px-3 py-2" data-testid="sales-order-terms">
                <option :value="null">{{ t('salesOrdersTermsNone') }}</option>
                <option v-for="term in terms" :key="term.id" :value="term.id">{{ term.name }}</option>
              </select>
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersSalesRep') }}</span>
              <select v-model="formSalesRep" class="ui-field px-3 py-2" data-testid="sales-order-rep">
                <option :value="null">{{ t('salesOrdersSalesRepNone') }}</option>
                <option v-for="employee in employees" :key="employee.id" :value="employee.id">{{ employee.display_name }}</option>
              </select>
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersCustomerPO') }}</span>
              <input v-model="formCustomerPO" maxlength="100" class="ui-field px-3 py-2" data-testid="sales-order-customer-po">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersShipDate') }}</span>
              <input v-model="formShipDate" type="date" class="ui-field px-3 py-2" data-testid="sales-order-ship-date">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersShipVia') }}</span>
              <input v-model="formShipVia" maxlength="255" class="ui-field px-3 py-2" data-testid="sales-order-ship-via">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersFob') }}</span>
              <input v-model="formFob" maxlength="255" class="ui-field px-3 py-2" data-testid="sales-order-fob">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('salesOrdersTrackingNo') }}</span>
              <input v-model="formTrackingNo" maxlength="255" class="ui-field px-3 py-2" data-testid="sales-order-tracking-no">
            </label>
          </div>
          <label class="block text-sm ">
              <span class="font-medium">{{ t('salesOrdersMemo') }}</span>
              <input v-model="formMemo" class="ui-field px-3 py-2" data-testid="sales-order-memo">
            </label>
          <label class="block text-sm ">
              <span class="font-medium">{{ t('salesOrdersCustomerMessage') }}</span>
              <textarea v-model="formMessage" rows="2" class="ui-field px-3 py-2" data-testid="sales-order-message"></textarea>
              <span class="mt-1 block text-xs text-muted-foreground">Shown to the customer on the printed sales order.</span>
            </label>

          <div class="space-y-3">
            <SalesLineTable :company="slug" layout="sales-order-lines" @add-line="addLine">
              <thead role="rowgroup" class="bg-muted">
                <tr role="row">
                  <SalesLineHeading column="item">Item</SalesLineHeading>
                  <th scope="col" role="columnheader" data-col-flex>Description</th>
                  <SalesLineHeading column="service-date">Service date</SalesLineHeading>
                  <SalesLineHeading column="account">Account</SalesLineHeading>
                  <SalesLineHeading column="qty" numeric>Qty</SalesLineHeading>
                  <SalesLineHeading column="unit-price" numeric>Unit price</SalesLineHeading>
                  <SalesLineHeading column="discount" numeric>Disc %</SalesLineHeading>
                  <SalesLineHeading column="tax">Tax</SalesLineHeading>
                  <SalesLineHeading column="class" v-if="companyFeatures.enabled('features_classes')">Class</SalesLineHeading>
                  <SalesLineHeading column="location" v-if="companyFeatures.enabled('features_locations')">Location</SalesLineHeading>
                  <SalesLineHeading column="amount" numeric>Amount</SalesLineHeading>
                  <th scope="col" role="columnheader" class="sales-col-actions"><span class="sr-only">Line actions</span></th>
                </tr>
              </thead>
              <tbody v-for="(line, index) in formLines" :key="line.key" role="rowgroup">
                <tr role="row" class="sales-line-primary" data-line-row>
                  <td role="cell">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label"><span>{{ t('salesOrdersLineItem') }}</span></span>
                      <UiItemCombo v-model="line.item_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-item' : undefined" @change="onItem(line)"
                        :options="comboOptions(catalogItems, (item) => ({ value: item.id, label: item.name }), { value: null, label: t('salesOrdersLineNoItem') })" placeholder="Search items…"
                      />
                    </label>
                  </td>
                  <td role="cell" data-line-description>
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label"><span>{{ t('salesOrdersLineDescription') }}</span></span>
                      <input v-model="line.description" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-description' : undefined">
                    </label>
                  </td>
                  <td role="cell">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label">Service date</span>
                      <input aria-label="Service date" v-model="line.service_date" type="date" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-service-date' : undefined">
                    </label>
                  </td>
                  <td role="cell">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label"><span>{{ t('salesOrdersLineAccount') }}</span></span>
                      <UiAccountCombo v-model="line.account_id" @change="onAccount(line)" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-account' : undefined"
                        :options="comboOptions(selectableAccounts, (account) => ({ value: account.id, label: `${account.code} — ${account.name}` }), { value: null, label: t('salesOrdersLineChooseAccount') })" placeholder="Search accounts…"
                      />
                    </label>
                  </td>
                  <td role="cell">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label"><span>{{ t('salesOrdersLineQuantity') }}</span></span>
                      <input v-model="line.quantity" inputmode="decimal" class="text-right tabular-nums ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-quantity' : undefined">
                    </label>
                  </td>
                  <td role="cell">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label"><span>{{ t('salesOrdersLineUnitPrice') }}</span></span>
                      <input v-model="line.unit_price" inputmode="decimal" class="text-right tabular-nums ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-unit-price' : undefined">
                    </label>
                  </td>
                  <td role="cell">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label">Disc %</span>
                      <input aria-label="Disc %" v-model="line.discount_pct" inputmode="decimal" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-discount' : undefined">
                    </label>
                  </td>
                  <td role="cell">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label"><span>{{ t('salesOrdersLineTax') }}</span></span>
                      <UiCombo v-model="line.tax_code_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-tax' : undefined"
                        :options="comboOptions(taxCodes, (code) => ({ value: code.id, label: `${code.code} ${code.rate}%` }), { value: null, label: t('salesOrdersLineNoTax') })" placeholder="Search tax codes…"
                      />
                    </label>
                    <details class="mt-1 text-xs">
                      <summary class="cursor-pointer text-muted-foreground">Tax details</summary>
                      <div class="mt-1 space-y-2">
                        <label class="block min-w-0 text-xs">
                          <span>{{ t('salesOrdersLineSecondaryTax') }}</span>
                          <UiCombo v-model="line.secondary_tax_code_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-secondary-tax' : undefined"
                            :options="comboOptions(taxCodes, (code) => ({ value: code.id, label: `${code.code} ${code.rate}%` }), { value: null, label: t('salesOrdersLineNoTax') })" placeholder="Search tax codes…"
                          />
                        </label>
                      </div>
                    </details>
                  </td>
                  <td role="cell" v-if="companyFeatures.enabled('features_classes')">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label">Class</span>
                      <select aria-label="Class" v-model="line.class_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-class' : undefined">
                          <option :value="null">{{ t('documentLineNone') }}</option>
                          <option v-for="option in classes" :key="option.id" :value="option.id">{{ option.name }}</option>
                        </select>
                    </label>
                  </td>
                  <td role="cell" v-if="companyFeatures.enabled('features_locations')">
                    <label class="block min-w-0 text-sm">
                      <span class="sales-line-label">Location</span>
                      <select aria-label="Location" v-model="line.location_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'sales-order-line-location' : undefined">
                          <option :value="null">{{ t('documentLineNone') }}</option>
                          <option v-for="option in locations" :key="option.id" :value="option.id">{{ option.name }}</option>
                        </select>
                    </label>
                  </td>
                  <td role="cell" class="whitespace-nowrap text-right"><output class="text-sm tabular-nums">{{ formatCents(lineAmounts(line).total) }}</output></td>
                  <td role="cell" class="text-right"><button type="button" class="ui-button ui-button-ghost ui-button-icon ui-button-sm" @click="removeLine(index)" tabindex="-1" aria-label="Remove line"><UiIcon name="x-mark" /></button></td>
                </tr>
              </tbody>
            </SalesLineTable>
          </div>

          <div class="sales-totals flex flex-wrap justify-end gap-x-6 gap-y-1 text-sm">
            <button type="button" class="ui-button ui-button-outline mr-auto" data-testid="sales-order-add-line" @click="addLine">{{ t('salesOrdersAddLine') }}</button>
            <span>{{ t('salesOrdersSubtotal') }}: <span class="font-mono" data-testid="sales-order-subtotal">{{ formatCents(formTotals.subtotal) }}</span></span>
            <span>{{ t('salesOrdersTax') }}: <span class="font-mono" data-testid="sales-order-tax">{{ formatCents(formTotals.tax) }}</span></span>
            <span class="font-semibold">{{ t('salesOrdersTotal') }}: <span class="font-mono" data-testid="sales-order-total">{{ formatCents(formTotals.total) }}</span></span>
          </div>

          <div class="flex flex-wrap gap-3">
            <button type="submit" class="ui-button ui-button-primary" data-testid="sales-order-save">{{ t('salesOrdersSave') }}</button>
            <RouterLink :to="{ name: isEdit && current ? 'sales-orders-show' : 'sales-orders', params: isEdit && current ? { company: slug, id: current.id } : { company: slug } }" class="ui-button ui-button-outline">
              {{ t('salesOrdersCancel') }}
            </RouterLink>
          </div>
        </fieldset>
      </form>
    </section>

    <section v-else-if="current" class="mt-5" data-testid="sales-order-show">


      <div class="mt-4 grid gap-4 sm:grid-cols-3">
        <p class="text-sm"><span class="text-muted-foreground">{{ t('salesOrdersCustomer') }}:</span> {{ current.contact_name }}</p>
        <p class="text-sm"><span class="text-muted-foreground">{{ t('salesOrdersDate') }}:</span> {{ current.order_date }}</p>
        <p class="text-sm"><span class="text-muted-foreground">{{ t('salesOrdersExpected') }}:</span> {{ current.expected_date || '—' }}</p>
        <p v-if="current.terms_name" class="text-sm"><span class="text-muted-foreground">{{ t('salesOrdersTerms') }}:</span> {{ current.terms_name }}</p>
        <p v-if="current.sales_rep_name" class="text-sm"><span class="text-muted-foreground">{{ t('salesOrdersSalesRep') }}:</span> {{ current.sales_rep_name }}</p>
      </div>
      <p v-if="current.memo" class="mt-3 text-sm">{{ current.memo }}</p>
      <p v-if="current.customer_message" class="mt-1 text-sm text-muted-foreground">{{ current.customer_message }}</p>

      <div v-if="fulfilling" class="mt-4 rounded-lg border border-border p-4" data-testid="sales-order-fulfill-panel">
        <h2 class="text-lg font-semibold">{{ t('salesOrdersFulfillHeading') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('salesOrdersFulfillIntro') }}</p>
        <div class="mt-3 overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted"><tr>
              <th class="px-3 py-2 text-left">{{ t('salesOrdersLineDescription') }}</th>
              <th class="px-3 py-2 text-right">{{ t('salesOrdersQuantityOrdered') }}</th>
              <th class="px-3 py-2 text-right">{{ t('salesOrdersQuantityInvoiced') }}</th>
              <th class="px-3 py-2 text-right">{{ t('salesOrdersQuantityBackordered') }}</th>
              <th class="px-3 py-2 text-right">{{ t('salesOrdersInvoiceNow') }}</th>
            </tr></thead>
            <tbody class="divide-y divide-border">
              <tr v-for="line in current.lines" :key="line.id">
                <td class="px-3 py-2">{{ line.description || '—' }}</td>
                <td class="px-3 py-2 whitespace-nowrap text-right font-mono">{{ trimQty(line.quantity) }}</td>
                <td class="px-3 py-2 whitespace-nowrap text-right font-mono">{{ trimQty(line.qty_invoiced) }}</td>
                <td class="px-3 py-2 whitespace-nowrap text-right font-mono">{{ trimQty(line.qty_backordered) }}</td>
                <td class="px-3 py-2 text-right">
                  <input
                    v-if="Number(trimQty(line.qty_backordered)) > 0"
                    v-model="fulfillQty[line.id]"
                    inputmode="decimal"
                    class="w-24 rounded-md border border-border bg-card px-2 py-1 text-right"
                    :data-testid="`sales-order-fulfill-qty-${line.id}`"
                  >
                  <span v-else class="text-muted-foreground">—</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="mt-4 flex flex-wrap justify-end gap-2">
          <button type="button" class="ui-button ui-button-outline" @click="fulfilling = false">{{ t('salesOrdersFulfillCancel') }}</button>
          <button type="button" class="ui-button ui-button-primary" :disabled="fulfillingBusy" data-testid="sales-order-fulfill-submit" @click="fulfill">{{ t('salesOrdersFulfillCreate') }}</button>
        </div>
      </div>

      <div class="mt-4 ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted"><tr>
            <th class="px-4 py-2 text-left">{{ t('salesOrdersLineDescription') }}</th>
            <th class="px-4 py-2 text-left">{{ t('salesOrdersLineAccount') }}</th>
            <th class="px-4 py-2 text-right">{{ t('salesOrdersQuantityOrdered') }}</th>
            <th class="px-4 py-2 text-right">{{ t('salesOrdersQuantityInvoiced') }}</th>
            <th class="px-4 py-2 text-right">{{ t('salesOrdersQuantityBackordered') }}</th>
            <th class="px-4 py-2 text-right">{{ t('salesOrdersLineUnitPrice') }}</th>
            <th class="px-4 py-2 text-right">{{ t('salesOrdersTax') }}</th>
            <th class="px-4 py-2 text-right">{{ t('salesOrdersLineTotal') }}</th>
          </tr></thead>
          <tbody class="divide-y divide-border">
            <tr v-for="line in current.lines" :key="line.id" data-testid="sales-order-line">
              <td class="px-4 py-2">{{ line.description || '—' }}</td>
              <td class="px-4 py-2 text-muted-foreground">{{ accountLabel(line.account_id) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ trimQty(line.quantity) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ trimQty(line.qty_invoiced) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ trimQty(line.qty_backordered) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(line.unit_price_cents) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(line.line_tax_cents + line.secondary_tax_cents) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(line.line_total_cents) }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <div class="mt-4 flex justify-end gap-6 text-sm">
        <span>{{ t('salesOrdersSubtotal') }}: <span class="font-mono">{{ formatCents(current.subtotal_cents) }}</span></span>
        <span>{{ t('salesOrdersTax') }}: <span class="font-mono">{{ formatCents(current.tax_cents) }}</span></span>
        <span class="font-semibold">{{ t('salesOrdersTotal') }}: <span class="font-mono">{{ formatCents(current.total_cents) }}</span></span>
      </div>

      <div v-if="current.invoices.length" class="mt-6">
        <h2 class="text-lg font-semibold">{{ t('salesOrdersInvoicesHeading') }}</h2>
        <div class="mt-2 ui-card overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted"><tr>
              <th class="px-4 py-2 text-left">{{ t('salesOrdersColInvoiceNumber') }}</th>
              <th class="px-4 py-2 text-left">{{ t('salesOrdersColInvoiceDate') }}</th>
              <th class="px-4 py-2 text-right">{{ t('salesOrdersColInvoiceTotal') }}</th>
              <th class="px-4 py-2 text-left">{{ t('salesOrdersColInvoiceStatus') }}</th>
            </tr></thead>
            <tbody class="divide-y divide-border">
              <tr v-for="invoice in current.invoices" :key="invoice.id" data-testid="sales-order-invoice-row">
                <td class="px-4 py-2 font-mono">
                  <RouterLink :to="{ name: 'sales-invoices', params: { company: slug } }" class="underline">{{ invoice.invoice_no }}</RouterLink>
                </td>
                <td class="px-4 py-2 whitespace-nowrap">{{ invoice.invoice_date }}</td>
                <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(invoice.total_cents) }}</td>
                <td class="px-4 py-2 capitalize">{{ documentStatusLabel(invoice.status) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <AttachmentsPanel class="mt-6" :slug="slug" document-type="sales_order" :document-id="current.id" />
    </section>
  </AppShell>
</template>
