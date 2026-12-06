<script setup lang="ts">
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import SalesLineTable from '@/documents/SalesLineTable.vue'
import SalesLineHeading from '@/documents/SalesLineHeading.vue'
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
import { applyCatalogItem } from '@/documents/salesLineDefaults'
import { formAccountOptions, type FormAccountOption, formReferenceOptions, formContactOptions, type FormContactOption, type CatalogItemRow } from '@/reference/api'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
} from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import { useCompanyFeatures } from '@/companies/features'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useRecordActionLease } from '@/editlock/useRecordActionLease'
import { contactsApi, type ContactRecord, type ContactsApi } from '@/contacts/api'
import { type InventoryApi } from '@/inventory/api'
import type { CatalogSalesItem } from '@/documents/salesLineDefaults'
import {
  type ClassificationRow,
  type LocationRow,
  type PaymentTermRow,
  type ReferenceListsApi,
  type TaxCodeRow,
} from '@/reference/api'
import {
  EstimatesApiError,
  estimatesApi,
  type EstimateDetail,
  type EstimateLine,
  type EstimateLineInput,
  type EstimateStatus,
  type EstimateSummary,
  type EstimateWritePayload,
  type EstimatesApi,
} from '@/estimates/api'
import { lineSubtotalCents, parseQuantityToScaledUnits } from '@/documents/api'
import { taxCentsFromPercent } from '@/documents/salesTax'

const props = defineProps<{
  locks?: EditLocksApi
  api?: EstimatesApi
  contacts?: Pick<ContactsApi, 'listContacts'>
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  catalog?: Pick<InventoryApi, 'listAllItems'>
  taxCodesApi?: Pick<ReferenceListsApi, 'get'>
}>()

const api = props.api ?? estimatesApi
const directory = props.contacts ?? contactsApi
const taxCodeLists = props.taxCodesApi ?? formReferenceOptions('estimates', () => route.params.id)
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const routeID = computed(() => {
  const raw = route.params.id
  const parsed = typeof raw === 'string' ? Number.parseInt(raw, 10) : Number.NaN
  return Number.isFinite(parsed) ? parsed : 0
})
const isCreate = computed(() => route.name === 'estimates-create')
const isEdit = computed(() => route.name === 'estimates-edit')
const isShow = computed(() => route.name === 'estimates-show')
const isForm = computed(() => isCreate.value || isEdit.value)

interface LineDraft {
  key: number
  account_id: number | null
  item_id: number | null
  tax_code_id: number | null
  secondary_tax_code_id: number | null
  class_id: number | null
  location_id: number | null
  fund_id: number | null
  description: string
  service_date: string
  quantity: string
  unit_price: string
  discount_pct: string
}

let nextLineKey = 0

function blankLine(): LineDraft {
  nextLineKey += 1
  return {
    key: nextLineKey,
    account_id: null,
    item_id: null,
    tax_code_id: null,
    secondary_tax_code_id: null,
    class_id: null,
    location_id: null,
    fund_id: null,
    description: '',
    service_date: '',
    quantity: '1',
    unit_price: '',
    discount_pct: '',
  }
}

const estimates = ref<EstimateSummary[]>([])
const current = ref<EstimateDetail | null>(null)
const customers = ref<FormContactOption[]>([])
const accounts = ref<FormAccountOption[]>([])
const catalogItems = ref<CatalogSalesItem[]>([])
const salesTaxCodes = ref<TaxCodeRow[]>([])
const classOptions = ref<ClassificationRow[]>([])
const locationOptions = ref<LocationRow[]>([])
const termOptions = ref<PaymentTermRow[]>([])

const loading = ref(false)
const detailLoading = ref(false)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : 'all')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)

const { withLease } = useRecordActionLease({
  locks: props.locks,
  onBlocked: (message) => {
    errorText.value = message
  },
})

const formCustomer = ref<number | null>(null)
const formNewCustomer = ref('')
const formNumber = ref('')
const formDate = ref(todayDateString())
const formExpiry = ref('')
const formPO = ref('')
const formTerms = ref<number | null>(null)
const formMemo = ref('')
const formMessage = ref('')
const formLines = ref<LineDraft[]>([blankLine()])
const formError = ref('')

function describe(err: unknown): string {
  if (err instanceof EstimatesApiError) {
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

function statusLabel(status: EstimateStatus): string {
  switch (status) {
    case 'pending':
      return t('estimatesStatusPending')
    case 'accepted':
      return t('estimatesStatusAccepted')
    case 'rejected':
      return t('estimatesStatusRejected')
    case 'converted':
      return t('estimatesStatusConverted')
    case 'expired':
      return t('estimatesStatusExpired')
    default:
      return status
  }
}

function statusClass(status: EstimateStatus): string {
  switch (status) {
    case 'accepted':
      return 'bg-positive-bg text-positive'
    case 'rejected':
      return 'bg-danger-bg text-destructive'
    case 'converted':
      return 'bg-muted text-foreground'
    case 'expired':
      return 'border border-border bg-card text-muted-foreground'
    default:
      return 'bg-muted text-muted-foreground'
  }
}

function canConvert(estimate: EstimateSummary | null): boolean {
  return estimate?.effective_status === 'pending' || estimate?.effective_status === 'accepted'
}

function canEdit(estimate: EstimateSummary | null): boolean {
  return Boolean(estimate && estimate.status !== 'converted')
}

function canDelete(estimate: EstimateSummary | null): boolean {
  return Boolean(estimate && estimate.status !== 'converted')
}

function estimatePath(id: number, suffix = ''): string {
  return `/${slug.value}/estimates/${id}${suffix}`
}

const selectableAccounts = computed(() =>
  [...accounts.value].sort(
    (a, b) =>
      a.code.localeCompare(b.code, undefined, { numeric: true }) ||
      a.name.localeCompare(b.name) ||
      a.id - b.id,
  ),
)

function accountOptionLabel(account: FormAccountOption): string {
  return `${account.code} — ${account.name}`
}

function codeRate(id: number | null): string {
  if (!id) {
    return ''
  }
  return salesTaxCodes.value.find((code) => code.id === id)?.rate ?? ''
}

interface LineAmounts {
  gross: number
  discount: number
  subtotal: number
  tax: number
  total: number
  valid: boolean
}

function lineAmounts(line: LineDraft): LineAmounts {
  const unit = line.unit_price.trim() === '' ? null : parseDecimalToCents(line.unit_price)
  const quantity = parseQuantityToScaledUnits(line.quantity)
  const gross = unit !== null && quantity !== null ? lineSubtotalCents(unit, line.quantity) : null
  if (gross === null) {
    return { gross: 0, discount: 0, subtotal: 0, tax: 0, total: 0, valid: false }
  }
  const pct = line.discount_pct.trim()
  let discount = 0
  if (pct !== '' && gross > 0) {
    const parsed = Number(pct)
    if (!Number.isFinite(parsed) || parsed < 0 || parsed > 100) {
      return { gross, discount: 0, subtotal: 0, tax: 0, total: 0, valid: false }
    }
    discount = Math.round((gross * parsed) / 100)
    discount = Math.max(0, Math.min(discount, gross))
  }
  const subtotal = gross - discount
  const primary = line.tax_code_id ? taxCentsFromPercent(subtotal, codeRate(line.tax_code_id)) : 0
  const secondary = line.secondary_tax_code_id
    ? taxCentsFromPercent(subtotal, codeRate(line.secondary_tax_code_id))
    : 0
  if (primary === null || secondary === null) {
    return { gross, discount, subtotal, tax: 0, total: subtotal, valid: false }
  }
  return {
    gross,
    discount,
    subtotal,
    tax: primary + secondary,
    total: subtotal + primary + secondary,
    valid: quantity !== null && quantity >= 0 && unit !== null,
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

async function loadDirectory(): Promise<void> {
  const [customerList, accountList, itemList, taxList, termList] = await Promise.all([
    loadCustomers(),
    (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'estimates', route.params.id)),
    props.catalog?.listAllItems(slug.value) ?? taxCodeLists.get<CatalogItemRow>(slug.value, 'items').then((res) => res.items),
    taxCodeLists.get<TaxCodeRow>(slug.value, 'tax-codes'),
    taxCodeLists.get<PaymentTermRow>(slug.value, 'payment-terms'),
  ])
  customers.value = customerList
  accounts.value = accountList
  await loadDimensionOptions()
  catalogItems.value = itemList
    .filter((item) => 'active' in item ? item.active : !props.taxCodesApi || item.is_active)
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
  termOptions.value = termList.items.filter((row) => !props.taxCodesApi || row.is_active)
  salesTaxCodes.value = taxList.items.filter(
    (code) => !props.taxCodesApi || (code.is_active && (code.applies_to === '' || code.applies_to === 'both' || code.applies_to === 'sale_only')),
  )
}

async function loadCustomers(): Promise<FormContactOption[]> {
  if (!props.contacts) return formContactOptions(slug.value, 'estimates', route.params.id)
  const items: ContactRecord[] = []
  const seen = new Set<number>()
  let after: number | undefined
  for (let page = 0; page < 100; page += 1) {
    const result = await directory.listContacts(slug.value, {
      role: 'customer',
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

function estimateQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(statusFilter.value !== 'all' ? { status: statusFilter.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

function applyEstimateFilters(): void {
  listPage.value = 1
  void router.replace({ query: estimateQuery() })
  void refreshList()
}

function changeEstimatePage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: estimateQuery() })
  void refreshList()
}

async function refreshList(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const page = await api.listEstimates(slug.value, {
      search: search.value,
      status: statusFilter.value,
      page: listPage.value,
      per_page: 25,
    })
    estimates.value = page.items
    listMeta.value = page.meta ?? null
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function loadDimensionOptions(): Promise<void> {
  const classes = await taxCodeLists.get<ClassificationRow>(slug.value, 'classifications')
  classOptions.value = classes.items.filter((row) => !props.taxCodesApi || row.is_active)
  const locations = await taxCodeLists.get<LocationRow>(slug.value, 'locations')
  locationOptions.value = locations.items.filter((row) => !props.taxCodesApi || row.is_active)
}

function populateForm(estimate: EstimateDetail): void {
  formCustomer.value = estimate.contact_id
  formNewCustomer.value = ''
  formNumber.value = estimate.estimate_no
  formDate.value = estimate.estimate_date
  formExpiry.value = estimate.expires_on ?? ''
  formPO.value = estimate.customer_po ?? ''
  formTerms.value = estimate.terms_id ?? null
  formMemo.value = estimate.memo
  formMessage.value = estimate.customer_message
  formLines.value = estimate.lines.length
    ? estimate.lines.map((line) => lineToDraft(line))
    : [blankLine()]
  formError.value = ''
}

function lineToDraft(line: EstimateLine): LineDraft {
  nextLineKey += 1
  return {
    key: nextLineKey,
    account_id: line.account_id || null,
    item_id: line.item_id || null,
    tax_code_id: line.tax_code_id || null,
    secondary_tax_code_id: line.secondary_tax_code_id || null,
    class_id: line.class_id || null,
    location_id: line.location_id || null,
    fund_id: line.fund_id || null,
    description: line.description,
    service_date: line.service_date ?? '',
    quantity: line.quantity,
    unit_price: centsToDecimalString(line.unit_price_cents),
    discount_pct: line.line_discount_pct ?? '',
  }
}

function resetForm(): void {
  formCustomer.value = null
  formNewCustomer.value = ''
  formNumber.value = ''
  formDate.value = todayDateString()
  formExpiry.value = ''
  formPO.value = ''
  formTerms.value = null
  formMemo.value = ''
  formMessage.value = ''
  formLines.value = [blankLine()]
  formError.value = ''
  current.value = null
}

async function loadDetail(): Promise<void> {
  if (!routeID.value) {
    return
  }
  detailLoading.value = true
  loadError.value = ''
  try {
    const estimate = await api.getEstimate(slug.value, routeID.value)
    current.value = estimate
    if (isEdit.value) {
      populateForm(estimate)
    }
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    detailLoading.value = false
  }
}

async function loadRoute(): Promise<void> {
  errorText.value = ''
  statusText.value = ''
  if (isCreate.value) {
    resetForm()
    return
  }
  if (isEdit.value || isShow.value) {
    await loadDetail()
    return
  }
  await refreshList()
}

async function loadPage(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    await loadDirectory()
    await loadRoute()
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

onMounted(loadPage)
watch(() => route.fullPath, loadPage)

function onAccount(line: LineDraft): void {
  if (line.tax_code_id) {
    return
  }
  const account = accounts.value.find((row) => row.id === line.account_id)
  line.tax_code_id = usableDefaultTaxCodeId(account?.default_tax_code_id, salesTaxCodes.value, 'sale_only')
}

function chooseCustomer(): void {
  const selected = customers.value.find((row) => row.id === formCustomer.value)
  if (selected?.default_terms_id) formTerms.value = selected.default_terms_id
  const defaultTax = usableDefaultTaxCodeId(selected?.default_tax_code_id, salesTaxCodes.value, 'sale_only')
  if (!defaultTax) return
  for (const line of formLines.value) {
    if (!line.tax_code_id) line.tax_code_id = defaultTax
  }
}

function onItem(line: LineDraft): void {
  const item = catalogItems.value.find((row) => row.id === line.item_id)
  if (!item) {
    return
  }
  Object.assign(line, applyCatalogItem(line, item, centsToDecimalString, salesTaxCodes.value))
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

function buildPayload(): EstimateWritePayload | null {
  formError.value = ''
  if (!formCustomer.value && !formNewCustomer.value.trim()) {
    formError.value = t('estimatesRequiredCustomer')
    return null
  }
  const date = formDate.value.trim()
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) {
    formError.value = t('estimatesRequiredDate')
    return null
  }
  const expiry = formExpiry.value.trim()
  if (expiry !== '' && !/^\d{4}-\d{2}-\d{2}$/.test(expiry)) {
    formError.value = t('estimatesRequiredDate')
    return null
  }
  for (const line of formLines.value) {
    if (!line.account_id) {
      formError.value = t('estimatesRequiredLines')
      return null
    }
    if (parseDecimalToCents(line.unit_price) === null) {
      formError.value = t('estimatesInvalidAmount')
      return null
    }
    if (!lineAmounts(line).valid) {
      formError.value = t('estimatesInvalidQuantity')
      return null
    }
  }
  const lines: EstimateLineInput[] = formLines.value.map((line) => {
    const row: EstimateLineInput = {
      account_id: line.account_id as number,
      description: line.description.trim(),
      quantity: line.quantity.trim() || '1',
      unit_price_cents: parseDecimalToCents(line.unit_price) as number,
    }
    if (line.service_date.trim()) {
      row.service_date = line.service_date.trim()
    }
    if (line.discount_pct.trim()) {
      row.line_discount_pct = line.discount_pct.trim()
    }
    if (line.item_id) {
      row.item_id = line.item_id
    }
    if (line.tax_code_id) {
      row.tax_code_id = line.tax_code_id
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
    if (line.secondary_tax_code_id) {
      row.secondary_tax_code_id = line.secondary_tax_code_id
    }
    return row
  })
  const payload: EstimateWritePayload = {
    contact_id: formCustomer.value ?? 0,
    ...(formNewCustomer.value.trim() ? { new_contact_name: formNewCustomer.value.trim() } : {}),
    estimate_date: date,
    customer_po: formPO.value.trim(),
    ...(formTerms.value ? { terms_id: formTerms.value } : {}),
    memo: formMemo.value.trim(),
    customer_message: formMessage.value.trim(),
    lines,
  }
  if (formNumber.value.trim()) {
    payload.estimate_no = formNumber.value.trim()
  }
  if (expiry) {
    payload.expires_on = expiry
  }
  if (routeID.value) {
    payload.estimate_no = formNumber.value.trim() || undefined
  }
  return payload
}

async function saveEstimate(): Promise<void> {
  if (loading.value || loadError.value) return
  if (isEdit.value && !current.value) {
    formError.value = t('estimatesLoading')
    return
  }
  const payload = buildPayload()
  if (!payload) {
    return
  }
  const editing = current.value
  const run = async (): Promise<void> => {
    await perform(async () => {
      const saved = editing
        ? await api.updateEstimate(slug.value, editing.id, payload)
        : await api.createEstimate(slug.value, payload)
      await router.push({ name: 'estimates-show', params: { company: slug.value, id: saved.id } })
    })
  }
  if (editing && editing.record_id) {
    await withLease(slug.value, 'estimates', editing.record_id, run)
  } else {
    await run()
  }
}

async function runAction(action: 'accept' | 'reject' | 'convert' | 'convert-to-sales-order'): Promise<void> {
  const estimate = current.value
  if (!estimate) {
    return
  }
  const run = async (): Promise<void> => {
    await perform(async () => {
      await api.runEstimateAction(slug.value, estimate.id, action)
      await loadDetail()
      if (action === 'accept') {
        statusText.value = t('estimatesAccepted')
      } else if (action === 'reject') {
        statusText.value = t('estimatesRejected')
      } else if (action === 'convert') {
        statusText.value = t('estimatesConvertedInvoice')
      } else {
        statusText.value = t('estimatesConvertedOrder')
      }
    })
  }
  if (estimate.record_id) {
    await withLease(slug.value, 'estimates', estimate.record_id, run)
  } else {
    await run()
  }
}

async function deleteEstimate(): Promise<void> {
  const estimate = current.value
  if (!estimate || !canDelete(estimate)) {
    return
  }
  if (!window.confirm(t('estimatesConfirmDelete', { no: estimate.estimate_no }))) {
    return
  }
  const run = async (): Promise<void> => {
    await perform(async () => {
      await api.deleteEstimate(slug.value, estimate.id)
      await router.push({ name: 'estimates', params: { company: slug.value } })
    })
  }
  if (estimate.record_id) {
    await withLease(slug.value, 'estimates', estimate.record_id, run)
  } else {
    await run()
  }
}
const { scheduleSearch, searchNow } = useSalesListSearch(applyEstimateFilters)
</script>

<template>
  <AppShell>
    <section v-if="!isForm && !isShow">
      <UiPageHeader :title="t('estimatesTitle')" :description="t('estimatesIntro')">
        <RouterLink
          :to="{ name: 'estimates-create', params: { company: slug } }"
          class="ui-button ui-button-primary"
          data-testid="new-estimate"
        >
          <UiIcon name="plus" /> {{ t('estimatesNew') }}
        </RouterLink>
      </UiPageHeader>

      <form class="mt-4 flex flex-col gap-3 sm:flex-row" @submit.prevent="searchNow">
        <input
          v-model="search"
          type="search"
          class="ui-field px-3 py-2 text-sm sm:max-w-md"
          :placeholder="t('estimatesSearch')"
          data-testid="estimate-search"
          @input="scheduleSearch"
        />
        <select
          v-model="statusFilter"
          class="rounded-md border border-border bg-card px-3 py-2 text-sm"
          data-testid="estimate-status-filter"
          @change="searchNow"
        >
          <option value="all">{{ t('estimatesAllStatuses') }}</option>
          <option value="pending">{{ t('estimatesStatusPending') }}</option>
          <option value="accepted">{{ t('estimatesStatusAccepted') }}</option>
          <option value="rejected">{{ t('estimatesStatusRejected') }}</option>
          <option value="converted">{{ t('estimatesStatusConverted') }}</option>
          <option value="expired">{{ t('estimatesStatusExpired') }}</option>
        </select>
        <button type="submit" class="ui-button ui-button-outline">Search</button>
      </form>

      <Notice v-if="loadError" kind="error" :message="loadError" class="mt-3" />
      <Notice v-if="statusText" kind="status" :message="statusText" class="mt-3" />

      <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('estimatesLoading') }}</p>
      <p v-else-if="estimates.length === 0" class="mt-6 text-sm text-muted-foreground">{{ t('estimatesEmpty') }}</p>
      <div v-else class="mt-4 ui-card overflow-x-auto sales-card-list">
        <table role="table" class="ui-table" data-testid="estimate-table">
          <thead role="rowgroup" class="bg-muted">
            <tr role="row">
              <th role="columnheader" class="px-4 py-2 text-left">{{ t('estimatesColDate') }}</th>
              <th role="columnheader" class="px-4 py-2 text-left">{{ t('estimatesColNumber') }}</th>
              <th role="columnheader" class="px-4 py-2 text-left">{{ t('estimatesColCustomer') }}</th>
              <th role="columnheader" class="px-4 py-2 text-left">{{ t('estimatesColExpires') }}</th>
              <th role="columnheader" class="px-4 py-2 text-right">{{ t('estimatesColTotal') }}</th>
              <th role="columnheader" class="px-4 py-2 text-left">{{ t('estimatesColStatus') }}</th>
            </tr>
          </thead>
          <tbody role="rowgroup" class="divide-y divide-border">
            <tr role="row" v-for="estimate in estimates" :key="estimate.id" :data-testid="`estimate-row-${estimate.id}`">
              <td role="cell" data-card="detail" class="px-4 py-2 whitespace-nowrap">{{ estimate.estimate_date }}</td>
              <td role="cell" data-card="title" class="px-4 py-2 font-mono">
                <RouterLink :to="estimatePath(estimate.id)" class="underline whitespace-nowrap">{{ estimate.estimate_no }}</RouterLink>
              </td>
              <td role="cell" data-card="detail" class="px-4 py-2">{{ estimate.contact_name }}</td>
              <td role="cell" data-card="detail" class="px-4 py-2 whitespace-nowrap">{{ estimate.expires_on || '—' }}</td>
              <td role="cell" data-card="amount" class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(estimate.total_cents) }}</td>
              <td role="cell" data-card="badge" class="px-4 py-2">
                <UiBadge :data-testid="`estimate-status-${estimate.id}`" :tone="estimate.effective_status === 'pending' ? 'warning' : estimate.effective_status === 'accepted' ? 'info' : estimate.effective_status === 'rejected' ? 'danger' : estimate.effective_status === 'converted' ? 'positive' : 'neutral'">{{ statusLabel(estimate.effective_status) }}</UiBadge>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="loading" data-testid="estimate-pagination" previous-testid="estimate-previous" next-testid="estimate-next"
        @change="changeEstimatePage"
      />
    </section>

    <section v-else-if="isForm">
      <RouterLink :to="`/${slug}/estimates`" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline"><UiIcon name="chevron-left" /> Estimates</RouterLink>
      <UiPageHeader :title="isCreate ? t('estimatesCreateHeading') : t('estimatesEditHeading')" />
      <Notice v-if="formError" kind="error" :message="formError" class="mt-3" />
      <Notice v-if="errorText" kind="error" :message="errorText" class="mt-3" />
      <Notice v-if="loadError" kind="error" :message="loadError" class="mt-3" />
      <form class="mt-4 min-w-0 space-y-4" data-testid="estimate-form" @submit.prevent="saveEstimate">
        <div class="grid gap-4 sm:grid-cols-2">
          <label class="block text-sm">
            <span class="font-medium">{{ t('estimatesCustomer') }}</span>
            <UiContactCombo v-model="formCustomer" @change="chooseCustomer" class="ui-field px-3 py-2" data-testid="estimate-customer"
              :options="comboOptions(customers, (customer) => ({ value: customer.id, label: customer.display_name }), { value: null, label: t('estimatesCustomerPlaceholder') })" v-model:new-name="formNewCustomer" new-name-testid="estimate-new-customer" create-label="customer" placeholder="Search or type to add a new customer…"
            />
          </label>
          <label class="block text-sm">
            <span class="font-medium">{{ t('estimatesNumber') }}</span>
            <input v-model="formNumber" class="ui-field px-3 py-2" data-testid="estimate-number" />
            <span class="mt-1 block text-xs text-muted-foreground">{{ t('estimatesNumberHint') }}</span>
          </label>
          <label class="block text-sm">
            <span class="font-medium">{{ t('estimatesDate') }}</span>
            <input v-model="formDate" type="date" class="ui-field px-3 py-2" data-testid="estimate-date" />
          </label>
          <label class="block text-sm">
            <span class="font-medium">{{ t('estimatesExpiresOn') }}</span>
            <input v-model="formExpiry" type="date" class="ui-field px-3 py-2" data-testid="estimate-expiry" />
          </label>
          <label class="block text-sm">
            <span class="font-medium">{{ t('salesOrdersTerms') }}</span>
            <select v-model.number="formTerms" class="ui-field px-3 py-2" data-testid="estimate-terms">
              <option :value="null">{{ t('salesOrdersTermsNone') }}</option>
              <option v-for="term in termOptions" :key="term.id" :value="term.id">{{ term.name }}</option>
            </select>
          </label>
          <label class="block text-sm">
            <span class="font-medium">{{ t('estimatesCustomerPO') }}</span>
            <input v-model="formPO" class="ui-field px-3 py-2" data-testid="estimate-po" />
          </label>
        </div>
        <label class="block text-sm">
            <span class="font-medium">{{ t('estimatesMemo') }}</span>
            <input v-model="formMemo" class="ui-field px-3 py-2" data-testid="estimate-memo" />
          </label>
        <label class="block text-sm">
          <span class="font-medium">{{ t('estimatesCustomerMessage') }}</span>
          <textarea v-model="formMessage" rows="2" class="ui-field px-3 py-2" data-testid="estimate-message" />
          <span class="mt-1 block text-xs text-muted-foreground">Shown to the customer on the printed estimate.</span>
        </label>

        <div class="space-y-3">
          <SalesLineTable :company="slug" layout="estimate-lines" @add-line="addLine">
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
                    <span class="sales-line-label"><span>{{ t('estimatesLineItem') }}</span></span>
                    <UiItemCombo v-model="line.item_id" :data-testid="index === 0 ? 'estimate-line-item' : undefined" class="ui-field px-2 py-1.5" @change="onItem(line)"
                      :options="comboOptions(catalogItems, (item) => ({ value: item.id, label: item.name }), { value: null, label: t('estimatesLineNoItem') })" placeholder="Search items…"
                    />
                  </label>
                </td>
                <td role="cell" data-line-description>
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label"><span>{{ t('estimatesLineDescription') }}</span></span>
                    <input v-model="line.description" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-description' : undefined" />
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Service date</span>
                    <input aria-label="Service date" v-model="line.service_date" type="date" class="ui-field px-2 py-1.5" />
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label"><span>{{ t('estimatesLineAccount') }}</span></span>
                    <UiAccountCombo v-model="line.account_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-account' : undefined" @change="onAccount(line)"
                      :options="comboOptions(selectableAccounts, (account) => ({ value: account.id, label: accountOptionLabel(account) }), { value: null, label: t('estimatesLineChooseAccount') })" placeholder="Search accounts…"
                    />
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label"><span>{{ t('estimatesLineQuantity') }}</span></span>
                    <input v-model="line.quantity" inputmode="decimal" class="text-right tabular-nums ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-quantity' : undefined" />
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label"><span>{{ t('estimatesLineUnitPrice') }}</span></span>
                    <input v-model="line.unit_price" inputmode="decimal" class="text-right tabular-nums ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-unit-price' : undefined" />
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Disc %</span>
                    <input aria-label="Disc %" v-model="line.discount_pct" inputmode="decimal" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-discount' : undefined" />
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label"><span>{{ t('estimatesLineTax') }}</span></span>
                    <UiCombo v-model="line.tax_code_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-tax' : undefined"
                      :options="comboOptions(salesTaxCodes, (code) => ({ value: code.id, label: `${code.code} ${code.rate}%` }), { value: null, label: t('estimatesLineNoTax') })" placeholder="Search tax codes…"
                    />
                  </label>
                  <details class="mt-1 text-xs">
                    <summary class="cursor-pointer text-muted-foreground">Tax details</summary>
                    <div class="mt-1 space-y-2">
                      <label class="block min-w-0 text-xs">
                        <span>{{ t('estimatesLineSecondaryTax') }}</span>
                        <UiCombo v-model="line.secondary_tax_code_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-secondary-tax' : undefined"
                          :options="comboOptions(salesTaxCodes, (code) => ({ value: code.id, label: `${code.code} ${code.rate}%` }), { value: null, label: t('estimatesLineNoTax') })" placeholder="Search tax codes…"
                        />
                      </label>
                    </div>
                  </details>
                </td>
                <td role="cell" v-if="companyFeatures.enabled('features_classes')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Class</span>
                    <select aria-label="Class" v-model.number="line.class_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-class' : undefined">
                        <option :value="null">{{ t('documentLineNone') }}</option>
                        <option v-for="option in classOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                  </label>
                </td>
                <td role="cell" v-if="companyFeatures.enabled('features_locations')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Location</span>
                    <select aria-label="Location" v-model.number="line.location_id" class="ui-field px-2 py-1.5" :data-testid="index === 0 ? 'estimate-line-location' : undefined">
                        <option :value="null">{{ t('documentLineNone') }}</option>
                        <option v-for="option in locationOptions" :key="option.id" :value="option.id">{{ option.name }}</option>
                      </select>
                  </label>
                </td>
                <td role="cell" class="whitespace-nowrap text-right"><output class="text-sm tabular-nums">{{ formatCents(lineAmounts(line).total) }}</output></td>
                <td role="cell" class="text-right"><button type="button" class="ui-button ui-button-ghost ui-button-icon ui-button-sm" @click="removeLine(index)" tabindex="-1" aria-label="Remove line"><UiIcon name="x-mark" /></button></td>
              </tr>
            </tbody>
          </SalesLineTable>
        </div>

        <div class="sales-totals flex flex-wrap items-center justify-between gap-3">
          <button type="button" class="ui-button ui-button-outline" @click="addLine">{{ t('estimatesAddLine') }}</button>
          <div class="flex flex-wrap gap-x-6 gap-y-1 text-sm">
            <span>{{ t('estimatesSubtotal') }}: <span class="font-mono" data-testid="estimate-subtotal">{{ formatCents(formTotals.subtotal) }}</span></span>
            <span>{{ t('estimatesTax') }}: <span class="font-mono" data-testid="estimate-tax">{{ formatCents(formTotals.tax) }}</span></span>
            <span class="font-semibold">{{ t('estimatesTotal') }}: <span class="font-mono" data-testid="estimate-total">{{ formatCents(formTotals.total) }}</span></span>
          </div>
        </div>

        <div class="flex gap-3">
          <button type="submit" class="ui-button ui-button-primary" data-testid="estimate-save">
            {{ t('estimatesSave') }}
          </button>
          <RouterLink :to="{ name: 'estimates', params: { company: slug } }" class="ui-button ui-button-outline">
            {{ t('estimatesCancel') }}
          </RouterLink>
        </div>
      </form>
    </section>

    <section v-else data-testid="estimate-show">
      <RouterLink :to="`/${slug}/estimates`" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline"><UiIcon name="chevron-left" /> Estimates</RouterLink>
      <p v-if="detailLoading" class="text-sm text-muted-foreground">{{ t('estimatesLoading') }}</p>
      <p v-else-if="!current && loadError" class="text-sm text-destructive">{{ loadError }}</p>
      <template v-if="current">
        <UiPageHeader :title="`Estimate ${current.estimate_no}`" :description="current.contact_name">
          <div class="flex flex-wrap gap-2">
            <DocumentPrintButton :company="slug" :path="`estimates/${current.id}/print`" />
            <button
              v-if="canConvert(current)"
              type="button"
              class="ui-button ui-button-primary"
              data-testid="convert-estimate"
              @click="runAction('convert')"
            >{{ t('estimatesConvertInvoice') }}</button>
            <UiRowActions label="Actions" text="Actions" testid="estimate-actions-menu">
              <button
                v-if="canConvert(current)"
                type="button"
                class="ui-menu-item"
                data-testid="convert-estimate-to-order"
                @click="runAction('convert-to-sales-order')"
              >{{ t('estimatesConvertOrder') }}</button>
              <button
                v-if="current.status === 'pending'"
                type="button"
                class="ui-menu-item"
                data-testid="accept-estimate"
                @click="runAction('accept')"
              >{{ t('estimatesAccept') }}</button>
              <button
                v-if="current.status === 'pending' || current.status === 'accepted'"
                type="button"
                class="ui-menu-item"
                data-testid="reject-estimate"
                @click="runAction('reject')"
              >{{ t('estimatesReject') }}</button>
              <RouterLink
                v-if="canEdit(current)"
                :to="estimatePath(current.id, '/edit')"
                class="ui-menu-item"
                data-testid="edit-estimate"
              >{{ t('estimatesEdit') }}</RouterLink>
              <button
                v-if="canDelete(current)"
                type="button"
                class="ui-menu-item"
                data-testid="delete-estimate"
                @click="deleteEstimate"
              >{{ t('estimatesDelete') }}</button>
            </UiRowActions>
          </div>
        </UiPageHeader>

        <Notice v-if="errorText" kind="error" :message="errorText" class="mt-3" />
        <Notice v-if="statusText" kind="status" :message="statusText" class="mt-3" />

        <div class="mt-4 grid gap-4 sm:grid-cols-3">
          <p class="text-sm"><span class="text-muted-foreground">{{ t('estimatesColStatus') }}:</span>
            <span class="ml-2 inline-flex rounded-full px-2 py-0.5 text-xs" :class="statusClass(current.effective_status)">
              {{ statusLabel(current.effective_status) }}
            </span>
          </p>
          <p class="text-sm"><span class="text-muted-foreground">{{ t('estimatesDate') }}:</span> {{ current.estimate_date }}</p>
          <p class="text-sm"><span class="text-muted-foreground">{{ t('estimatesExpiresOn') }}:</span> {{ current.expires_on || '—' }}</p>
          <p v-if="current.customer_po" class="text-sm"><span class="text-muted-foreground">{{ t('estimatesCustomerPO') }}:</span> {{ current.customer_po }}</p>
          <p v-if="current.converted_invoice_id" class="text-sm">{{ t('estimatesLinkedInvoice') }} #{{ current.converted_invoice_id }}</p>
          <DocumentPrintButton :company="slug" :path="`sales-orders/${current.converted_sales_order_id}/print`" v-if="current.converted_sales_order_id" label="Print sales order" />
          <p v-if="current.converted_sales_order_id" class="text-sm">{{ t('estimatesLinkedOrder') }} #{{ current.converted_sales_order_id }}</p>
        </div>

        <p v-if="current.memo" class="mt-3 text-sm">{{ current.memo }}</p>
        <p v-if="current.customer_message" class="mt-1 text-sm text-muted-foreground">{{ current.customer_message }}</p>

        <div class="mt-4 ui-card overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted">
              <tr>
                <th class="px-4 py-2 text-left">{{ t('estimatesLineDescription') }}</th>
                <th class="px-4 py-2 text-left">{{ t('estimatesLineServiceDate') }}</th>
                <th class="px-4 py-2 text-right">{{ t('estimatesLineQuantity') }}</th>
                <th class="px-4 py-2 text-right">{{ t('estimatesLineUnitPrice') }}</th>
                <th class="px-4 py-2 text-right">{{ t('estimatesLineDiscount') }}</th>
                <th class="px-4 py-2 text-right">{{ t('estimatesTax') }}</th>
                <th class="px-4 py-2 text-right">{{ t('estimatesLineTotal') }}</th>
              </tr>
            </thead>
            <tbody class="divide-y divide-border">
              <tr v-for="line in current.lines" :key="line.id">
                <td class="px-4 py-2">{{ line.description || '—' }}</td>
                <td class="px-4 py-2">{{ line.service_date || '—' }}</td>
                <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ line.quantity }}</td>
                <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(line.unit_price_cents) }}</td>
                <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(line.line_discount_cents) }}</td>
                <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(line.line_tax_cents + line.secondary_tax_cents) }}</td>
                <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(line.line_total_cents) }}</td>
              </tr>
            </tbody>
          </table>
        </div>

        <div class="mt-4 flex justify-end gap-6 text-sm">
          <span>{{ t('estimatesSubtotal') }}: <span class="font-mono">{{ formatCents(current.subtotal_cents) }}</span></span>
          <span>{{ t('estimatesTax') }}: <span class="font-mono">{{ formatCents(current.tax_cents) }}</span></span>
          <span class="font-semibold">{{ t('estimatesTotal') }}: <span class="font-mono">{{ formatCents(current.total_cents) }}</span></span>
        </div>

        <AttachmentsPanel class="mt-4" :slug="slug" document-type="estimate" :document-id="current.id" />
      </template>
    </section>
  </AppShell>
</template>
