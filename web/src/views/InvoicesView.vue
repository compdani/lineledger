<script setup lang="ts">
import { useCompanyInvoiceSettingsWrite } from '@/documents/useCompanyInvoiceSettingsWrite'
import SalesFieldMenu from '@/documents/SalesFieldMenu.vue'
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import SalesLineTable from '@/documents/SalesLineTable.vue'
import SalesLineHeading from '@/documents/SalesLineHeading.vue'
import UiPagination from '@/components/ui/UiPagination.vue'
import UiRowActions from '@/components/ui/UiRowActions.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import "@/styles/sales.css"
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import UiCombo from '@/components/ui/UiCombo.vue'
import UiContactCombo from '@/components/ui/UiContactCombo'
import UiItemCombo from '@/components/ui/UiItemCombo'
import { comboOptions } from '@/components/ui/comboOptions'
import UiIcon from '@/components/ui/UiIcon.vue'
import { documentStatusLabel } from '@/format'
import { usableDefaultTaxCodeId } from '@/documents/taxDefaults'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  centsToDecimalString,
  formatCents,
  parseDecimalToCents,
} from '@/accounting/api'
import { invoiceSettingsApi, type InvoiceSettings, type InvoiceSettingsApi } from '@/companies/invoiceSettings'
import AppShell from '@/components/AppShell.vue'
import { useCompanyFeatures } from '@/companies/features'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'
import {
  documentsApi,
  DocumentsApiError,
  lineSubtotalCents,
  parseQuantityToScaledUnits,
  type DocumentsApi,
  type InvoicePaymentRequestWrite,
  type InvoiceResult,
  type InvoiceSummary,
  type SalesDocumentOptions,
} from '@/documents/api'
import { applyCatalogItem, type CatalogSalesItem } from '@/documents/salesLineDefaults'
import { lineAdjustmentCents, taxCentsFromPercent } from '@/documents/salesTax'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import { cachedMe } from '@/auth/session'
import { createPortalStaffApi, PortalStaffApiError } from '@/portal/staffApi'

const props = defineProps<{ api?: DocumentsApi; locks?: EditLocksApi; settings?: InvoiceSettingsApi }>()
const api = props.api ?? documentsApi
const route = useRoute()
const router = useRouter()
const settings = props.settings ?? invoiceSettingsApi
const slug = computed(() => String(route.params.company ?? ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const params = computed(() => ({ company: slug.value }))
const mode = computed(() => String(route.name))
const editing = computed(() => mode.value === 'sales-invoices-edit')
const form = computed(() => editing.value || mode.value === 'sales-invoices-create')
const listing = computed(() => mode.value === 'sales-invoices')
const lock = useServerEditLock({ locks: props.locks })

interface Line {
  key: number
  item_id: number | null
  account_id: number | null
  description: string
  service_date: string
  quantity: string
  unit_price: string
  tax: string
  tax_code_id: number | null
  secondary_tax_code_id: number | null
  class_id: number | null
  location_id: number | null
  fund_id: number | null
  discount_pct: string
  markup_pct: string
}

let nextKey = 0
function newLine(): Line {
  return {
    key: ++nextKey,
    item_id: null,
    account_id: null,
    description: '',
    service_date: '',
    quantity: '1',
    unit_price: '',
    tax: '',
    tax_code_id: null,
    secondary_tax_code_id: null,
    class_id: null,
    location_id: null,
    fund_id: null,
    discount_pct: '',
    markup_pct: '',
  }
}

const rows = ref<InvoiceSummary[]>([])
const invoice = ref<InvoiceResult | null>(null)
const options = ref<SalesDocumentOptions | null>(null)
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const status = ref(typeof route.query.status === 'string' ? route.query.status : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const confirming = ref<'void' | null>(null)

interface MilestoneRow {
  key: number
  label: string
  type: 'percent' | 'fixed'
  value: string
  due_date: string
}
const scheduleEditing = ref(false)
const scheduleError = ref('')
const milestones = ref<MilestoneRow[]>([])
let nextMilestoneKey = 0

function loadMilestones(): void {
  const rows = invoice.value?.payment_schedule?.requests ?? []
  milestones.value = rows.map((row) => ({
    key: ++nextMilestoneKey,
    label: row.label,
    type: row.request_type,
    value: row.request_type === 'percent'
      ? (row.percent ?? '')
      : centsToDecimalString(row.amount_cents),
    due_date: row.due_date ?? '',
  }))
}

function addMilestone(): void {
  milestones.value = [...milestones.value, { key: ++nextMilestoneKey, label: '', type: 'percent', value: '', due_date: '' }]
  scheduleEditing.value = true
}

function removeMilestone(index: number): void {
  milestones.value = milestones.value.filter((_, position) => position !== index)
}

async function savePaymentSchedule(): Promise<void> {
  const current = invoice.value
  if (!current) return
  const requests = milestones.value
    .filter((row) => row.label.trim() !== '' && row.value.trim() !== '')
    .map((row) => row.type === 'percent'
      ? { label: row.label.trim(), type: 'percent' as const, percent: row.value.trim(), ...(row.due_date ? { due_date: row.due_date } : {}) }
      : { label: row.label.trim(), type: 'fixed' as const, amount_cents: parseDecimalToCents(row.value), ...(row.due_date ? { due_date: row.due_date } : {}) })
  if (requests.some((row) => row.type === 'fixed' && row.amount_cents === null)) {
    scheduleError.value = 'Enter each fixed amount as dollars and cents.'
    return
  }
  busy.value = true
  scheduleError.value = ''
  try {
    if (!await lock.begin(slug.value, 'invoices', current.record_id ?? '')) {
      scheduleError.value = lock.message.value
      return
    }
    await api.saveInvoicePaymentSchedule(slug.value, current.id, requests as InvoicePaymentRequestWrite[], lock.credentials.value)
    invoice.value = await api.getInvoice(slug.value, current.id)
    loadMilestones()
    scheduleEditing.value = false
    notice.value = 'Payment schedule saved.'
  } catch (err) {
    scheduleError.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}

const customer = ref<number | null>(null)
const newCustomerName = ref('')
const number = ref('')
const date = ref('')
const dueDate = ref('')
const terms = ref<number | null>(null)
const salesRep = ref<number | null>(null)
const customerPO = ref('')
const shipDate = ref('')
const shipVia = ref('')
const fob = ref('')
const trackingNo = ref('')
const customerMessage = ref('')
const formStyleID = ref<number | null>(null)
const documentDiscountPct = ref('')
const fieldWrite = useCompanyInvoiceSettingsWrite(slug, props.locks)
const visibility = ref<Partial<InvoiceSettings> | null>(null)
const activeTemplates = computed(() => options.value?.invoice_templates?.filter((row) => row.is_active) ?? [])
const templateID = ref<number | null>(null)
const memo = ref('')
const lines = ref<Line[]>([newLine()])

const sendOpen = ref(false)
const sendTo = ref('')
const sendCc = ref('')
const sendBcc = ref('')
const sendCcSelf = ref(false)
const sendMessage = ref('')
const sending = ref(false)
const sendError = ref('')
const sendNotice = ref('')
const portalApi = createPortalStaffApi()

const paying = ref(false)
const payError = ref('')
const payDate = ref('')
const payAmount = ref('')
const payDeposit = ref<number | null>(null)
const payMethod = ref<number | null>(null)
const payReference = ref('')

const refunding = ref(false)
const refundError = ref('')
const refundSource = ref<number | null>(null)
const refundMethod = ref<'card' | 'cheque'>('card')
const refundAmount = ref('')
const refundDate = ref('')
const refundDeposit = ref<number | null>(null)
const refundBank = ref<number | null>(null)
const refundMethodID = ref<number | null>(null)
const refundReference = ref('')

const field = 'ui-field px-3 py-2 text-sm'
const button = 'ui-button ui-button-outline'
const primary = 'ui-button ui-button-primary'

const visibleRows = computed(() => rows.value)

function invoiceQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(status.value ? { status: status.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

async function loadInvoiceList(): Promise<void> {
  const page = await api.listInvoices(slug.value, {
    q: search.value.trim() || undefined,
    status: status.value || undefined,
    page: listPage.value,
    per_page: 25,
  })
  rows.value = page.items
  listMeta.value = page.meta ?? null
  void router.replace({ query: invoiceQuery() })
}

function applyInvoiceFilters(): void {
  listPage.value = 1
  void loadInvoiceList()
}

function changeInvoicePage(page: number): void {
  listPage.value = Math.max(1, page)
  void loadInvoiceList()
}

const incomeAccounts = computed(() => options.value?.accounts.filter((account) =>
  (account.active && account.type === 'income') || lines.value.some((line) => line.account_id === account.id)) ?? [])
const depositAccounts = computed(() => options.value?.deposit_accounts ?? [])
const bankAccounts = computed(() => options.value?.accounts.filter((account) =>
  account.active && account.subtype === 'bank') ?? [])
const catalogItems = computed<CatalogSalesItem[]>(() => (options.value?.items ?? []).filter((item) =>
  item.active || lines.value.some((line) => line.item_id === item.id)))

function describe(err: unknown): string {
  if (err instanceof DocumentsApiError) {
    if (err.payload && typeof err.payload === 'object' && 'errors' in err.payload) {
      const fields = (err.payload as { errors?: Record<string, string[]> }).errors ?? {}
      const text = Object.values(fields).flat().join(' ')
      if (text) return text
    }
    return err.message || 'The invoice request failed.'
  }
  return err instanceof Error ? err.message : 'The invoice request failed.'
}

function statusText(status: string): string {
  return documentStatusLabel(status)
}

function balanceOf(row: InvoiceSummary): number {
  return row.balance_cents ?? row.total_cents - row.amount_paid_cents - (row.reconciled_cents ?? 0)
}

function accountName(id: number | null): string {
  if (!id) return ''
  return options.value?.accounts.find((account) => account.id === id)?.name ?? String(id)
}

function codeRate(id: number | null): string {
  if (!id) return '0'
  return options.value?.tax_codes.find((code) => code.id === id)?.rate ?? '0'
}

function lineAmounts(line: Line) {
  const unit = line.unit_price.trim() === '' ? null : parseDecimalToCents(line.unit_price)
  const quantity = parseQuantityToScaledUnits(line.quantity)
  const gross = unit !== null && quantity !== null ? lineSubtotalCents(unit, line.quantity) : null
  const adjusted = gross === null ? null : lineAdjustmentCents(gross, line.discount_pct, line.markup_pct)
  const subtotal = adjusted?.subtotal ?? null
  let tax: number | null
  if (line.tax_code_id || line.secondary_tax_code_id) {
    const primary = line.tax_code_id && subtotal !== null ? taxCentsFromPercent(subtotal, codeRate(line.tax_code_id)) : 0
    const secondary = line.secondary_tax_code_id && subtotal !== null ? taxCentsFromPercent(subtotal, codeRate(line.secondary_tax_code_id)) : 0
    tax = primary === null || secondary === null ? null : primary + secondary
  } else {
    tax = line.tax.trim() === '' ? 0 : parseDecimalToCents(line.tax)
  }
  const valid = subtotal !== null && tax !== null && unit !== null && quantity !== null && quantity > 0
  return { subtotal: subtotal ?? 0, tax: tax ?? 0, total: (subtotal ?? 0) + (tax ?? 0), valid }
}

function documentDiscountCents(subtotal: number): number | null {
  const trimmed = documentDiscountPct.value.trim()
  if (trimmed === '') return 0
  if (!/^\d+(?:\.\d+)?$/.test(trimmed) || Number(trimmed) > 100) return null
  return Math.round((subtotal * Number(trimmed)) / 100)
}

const totals = computed(() => {
  let subtotal = 0
  let tax = 0
  let valid = true
  for (const line of lines.value) {
    const amounts = lineAmounts(line)
    if (!amounts.valid) valid = false
    subtotal += amounts.subtotal
    tax += amounts.tax
  }
  const discount = documentDiscountCents(subtotal)
  return { subtotal, tax, discount, total: subtotal + tax - (discount ?? 0), valid: valid && discount !== null }
})

function lineTotal(line: Line): number {
  return lineAmounts(line).total
}

function applyDueDate(): void {
  if (!date.value) return
  const term = options.value?.terms.find((row) => row.id === terms.value)
  if (!term) return
  const start = new Date(`${date.value}T00:00:00`)
  start.setDate(start.getDate() + term.days)
  dueDate.value = start.toISOString().slice(0, 10)
}

function chooseCustomer(): void {
  const picked = options.value?.customers.find((row) => row.id === customer.value)
  if (!picked) return
  if (picked.default_terms_id) {
    terms.value = picked.default_terms_id
    applyDueDate()
  }
  const defaultTax = usableDefaultTaxCodeId(picked.default_tax_code_id, options.value?.tax_codes ?? [], 'sale_only')
  if (defaultTax) {
    for (const line of lines.value) {
      if (!line.tax_code_id) line.tax_code_id = defaultTax
    }
  }
}

function chooseItem(line: Line): void {
  const item = catalogItems.value.find((row) => row.id === line.item_id)
  if (!item) return
  Object.assign(line, applyCatalogItem(line, item, centsToDecimalString, options.value?.tax_codes ?? [], true))
}

function chooseAccount(line: Line): void {
  if (line.tax_code_id) return
  const account = options.value?.accounts.find((row) => row.id === line.account_id)
  line.tax_code_id = usableDefaultTaxCodeId(account?.default_tax_code_id, options.value?.tax_codes ?? [], 'sale_only')
}

function addLine(): void {
  lines.value = [...lines.value, newLine()]
}

function removeLine(index: number): void {
  if (lines.value.length <= 1) return
  lines.value = lines.value.filter((_, position) => position !== index)
}

function loadForm(value: InvoiceResult | null, opts: SalesDocumentOptions): void {
  customer.value = value?.contact_id ?? null
  newCustomerName.value = ''
  number.value = value?.invoice_no ?? opts.next_invoice_number ?? ''
  date.value = value?.invoice_date ?? opts.today
  dueDate.value = value?.due_date ?? opts.today
  terms.value = value?.terms_id || null
  salesRep.value = value?.sales_rep_id || null
  customerPO.value = value?.customer_po ?? ''
  shipDate.value = value?.ship_date ?? ''
  shipVia.value = value?.ship_via ?? ''
  fob.value = value?.fob ?? ''
  trackingNo.value = value?.tracking_no ?? ''
  customerMessage.value = value?.customer_message ?? ''
  formStyleID.value = value?.form_style_id ?? (value ? null : (opts.default_form_style_id ?? null))
  documentDiscountPct.value = value?.document_discount_pct ?? ''
  templateID.value = null
  memo.value = value?.memo ?? ''
  lines.value = value?.lines?.map((line) => ({
    key: ++nextKey,
    item_id: line.item_id || null,
    account_id: line.account_id || null,
    description: line.description,
    service_date: line.service_date ?? '',
    quantity: line.quantity,
    unit_price: centsToDecimalString(line.unit_price_cents),
    tax: line.tax_code_id || line.secondary_tax_code_id ? '' : centsToDecimalString(line.line_tax_cents),
    tax_code_id: line.tax_code_id || null,
    secondary_tax_code_id: line.secondary_tax_code_id || null,
    class_id: line.class_id || null,
    location_id: line.location_id || null,
    fund_id: line.fund_id || null,
    discount_pct: line.line_discount_pct ?? '',
    markup_pct: line.line_markup_pct ?? '',
  })) ?? [newLine()]
  if (!lines.value.length) lines.value = [newLine()]
}

watch(() => route.fullPath, async (_, __, onCleanup) => {
  let cancelled = false
  onCleanup(() => { cancelled = true })
  const company = slug.value
  await lock.release()
  if (cancelled || !mode.value.startsWith('sales-invoices')) return
  loading.value = true
  error.value = ''
  notice.value = ''
  confirming.value = null
  paying.value = false
  refunding.value = false
  invoice.value = null
  scheduleEditing.value = false
  scheduleError.value = ''
  try {
    if (listing.value) {
      const page = await api.listInvoices(company, {
        q: search.value.trim() || undefined,
        status: status.value || undefined,
        page: listPage.value,
        per_page: 25,
      })
      if (!cancelled) {
        rows.value = page.items
        listMeta.value = page.meta ?? null
      }
      return
    }
    const id = Number(route.params.id)
    const current = Number.isSafeInteger(id) && id > 0 ? await api.getInvoice(company, id) : null
    if (cancelled) return
    invoice.value = current
    loadMilestones()
    const loaded = await api.getSalesDocumentOptions(company, 'invoices')
    if (cancelled) return
    options.value = loaded
    void settings.forDocuments(company).then((value) => {
      if (!cancelled) visibility.value = value
    }).catch(() => {
      if (!cancelled) visibility.value = null
    })
    if (!form.value) {
      if (!current) error.value = 'Invoice not found.'
      return
    }
    if (editing.value) {
      if (!current || current.status === 'voided') {
        error.value = 'This invoice cannot be edited.'
        return
      }
      await lock.begin(company, 'invoices', current.record_id ?? '')
      if (cancelled) return
    }
    loadForm(current, loaded)
  } catch (err) {
    if (!cancelled) error.value = describe(err)
  } finally {
    if (!cancelled) loading.value = false
  }
}, { immediate: true })

type VisibilityKey = keyof Pick<InvoiceSettings,
  'show_terms' | 'show_template' | 'show_sales_rep' | 'show_customer_po' | 'show_ship_date' |
  'show_ship_via' | 'show_fob' | 'show_tracking_no' | 'show_memo' | 'show_customer_message' |
  'show_item_column' | 'show_qty_column' | 'show_service_date_column' | 'show_discount_column' |
  'show_markup_column' | 'show_tax_column' | 'show_account_column' | 'show_class_column' |
  'show_location_column' | 'show_document_discount'>

function showField(key: VisibilityKey, fallback = true): boolean {
  const value = visibility.value ? visibility.value[key] : undefined
  return typeof value === 'boolean' ? value : fallback
}

async function toggleField(key: VisibilityKey, event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const checked = input.checked
  const company = slug.value
  const previous = visibility.value
  visibility.value = { ...previous, [key]: checked }
  try {
    const saved = await fieldWrite.save((lease) => settings.update(company, { [key]: checked }, lease))
    if (slug.value === company) visibility.value = saved
  } catch (err) {
    if (slug.value !== company) return
    visibility.value = previous
    input.checked = showField(key)
    error.value = err instanceof Error ? err.message : 'Could not save field visibility.'
  }
}

const fieldOptions = computed(() => {
  const rows = [
    ['show_terms', 'Terms'], ['show_template', 'Template'], ['show_sales_rep', 'Sales rep'],
    ['show_customer_po', 'Customer PO'], ['show_ship_date', 'Ship date'],
    ['show_ship_via', 'Ship via'], ['show_fob', 'FOB'], ['show_tracking_no', 'Tracking #'],
    ['show_memo', 'Memo'], ['show_customer_message', 'Customer message'],
    ['show_item_column', 'Item'], ['show_qty_column', 'Qty'],
    ['show_service_date_column', 'Service date'], ['show_discount_column', 'Disc %'],
    ['show_markup_column', 'Markup %'], ['show_tax_column', 'Tax'],
    ['show_account_column', 'Account'], ['show_class_column', 'Class'],
    ['show_location_column', 'Location'], ['show_document_discount', 'Document discount'],
  ] as const
  return companyFeatures.enabled('features_employees')
    ? rows
    : rows.filter((row) => row[0] !== 'show_sales_rep')
})

function payload() {
  if (!customer.value && !newCustomerName.value.trim()) {
    error.value = 'Select a customer or type a new one.'
    return null
  }
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date.value) || !/^\d{4}-\d{2}-\d{2}$/.test(dueDate.value)) {
    error.value = 'Enter valid invoice and due dates.'
    return null
  }
  if (documentDiscountCents(0) === null) {
    error.value = 'Enter a document discount between 0 and 100.'
    return null
  }
  const bodyLines = []
  for (const [index, line] of lines.value.entries()) {
    const unit = parseDecimalToCents(line.unit_price)
    const quantity = parseQuantityToScaledUnits(line.quantity)
    if (!line.account_id || unit === null || quantity === null || quantity <= 0) {
      error.value = `Check the account, quantity and price on line ${index + 1}.`
      return null
    }
    const amounts = lineAmounts(line)
    bodyLines.push({
      account_id: line.account_id,
      description: line.description.trim(),
      ...(line.service_date.trim() ? { service_date: line.service_date.trim() } : {}),
      quantity: line.quantity.trim(),
      unit_price_cents: unit,
      line_tax_cents: line.tax_code_id || line.secondary_tax_code_id ? 0 : amounts.tax,
      ...(line.item_id ? { item_id: line.item_id } : {}),
      ...(line.tax_code_id ? { tax_code_id: line.tax_code_id } : {}),
      ...(line.secondary_tax_code_id ? { secondary_tax_code_id: line.secondary_tax_code_id } : {}),
      ...(line.class_id ? { class_id: line.class_id } : {}),
      ...(line.location_id ? { location_id: line.location_id } : {}),
      ...(line.fund_id ? { fund_id: line.fund_id } : {}),
      ...(line.discount_pct.trim() ? { line_discount_pct: line.discount_pct.trim() } : {}),
      ...(line.markup_pct.trim() ? { line_markup_pct: line.markup_pct.trim() } : {}),
    })
  }
  return {
    contact_id: customer.value ?? 0,
    ...(newCustomerName.value.trim() ? { new_contact_name: newCustomerName.value.trim() } : {}),
    ...(number.value.trim() ? { invoice_no: number.value.trim() } : {}),
    invoice_date: date.value,
    due_date: dueDate.value,
    ...(terms.value ? { terms_id: terms.value } : {}),
    ...(salesRep.value ? { sales_rep_id: salesRep.value } : {}),
    customer_po: customerPO.value.trim(),
    form_style_id: formStyleID.value,
    ship_date: shipDate.value,
    ship_via: shipVia.value.trim(),
    fob: fob.value.trim(),
    tracking_no: trackingNo.value.trim(),
    customer_message: customerMessage.value,
    document_discount_pct: documentDiscountPct.value.trim(),
    memo: memo.value.trim(),
    lines: bodyLines,
  }
}

function trimQuantity(raw: string): string {
  const value = raw.trim()
  if (!value.includes('.')) return value
  const trimmed = value.replace(/0+$/, '').replace(/\.$/, '')
  return trimmed || '0'
}

function blankLine(line: Line): boolean {
  return !line.item_id && !line.account_id && !line.description.trim() && line.unit_price.trim() === ''
}

function applyTemplate(): void {
  const template = activeTemplates.value.find((row) => row.id === templateID.value)
  if (!template?.is_active || editing.value) return
  const additions: Line[] = template.lines.map((row) => ({
    key: ++nextKey,
    item_id: row.item_id || null,
    account_id: row.account_id || null,
    description: row.description ?? '',
    service_date: '',
    quantity: trimQuantity(row.quantity),
    unit_price: centsToDecimalString(row.unit_price_cents),
    tax: '',
    tax_code_id: row.tax_code_id || null,
    secondary_tax_code_id: row.secondary_tax_code_id || null,
    class_id: row.class_id || null,
    location_id: row.location_id || null,
    fund_id: null,
    discount_pct: row.line_discount_pct ?? '',
    markup_pct: row.line_markup_pct ?? '',
  }))
  if (lines.value.length === 1 && blankLine(lines.value[0])) {
    lines.value = additions
  } else {
    lines.value = [...lines.value, ...additions]
  }
}

function openSend(): void {
  const current = invoice.value
  if (!current) return
  sendOpen.value = true
  sendError.value = ''
  sendNotice.value = ''
  sendTo.value = current.contact_email ?? ''
  sendCc.value = ''
  sendBcc.value = ''
  sendMessage.value = options.value?.email_default_message ?? ''
  sendCcSelf.value = options.value?.email_cc_self ?? false
}

async function sendInvoice(): Promise<void> {
  const current = invoice.value
  if (!current || sending.value) return
  sending.value = true
  sendError.value = ''
  sendNotice.value = ''
  const cc = sendCc.value.trim()
  const self = cachedMe('staff')?.email ?? ''
  let ccValue = cc
  if (sendCcSelf.value && self && !sendTo.value.toLowerCase().includes(self.toLowerCase()) && !cc.toLowerCase().includes(self.toLowerCase())) {
    ccValue = ccValue ? `${ccValue}, ${self}` : self
  }
  try {
    const result = await portalApi.sendInvoice(slug.value, current.id, {
      ...(sendTo.value.trim() ? { to: sendTo.value.trim() } : {}),
      ...(ccValue ? { cc: ccValue } : {}),
      ...(sendBcc.value.trim() ? { bcc: sendBcc.value.trim() } : {}),
      ...(sendMessage.value.trim() ? { message: sendMessage.value.trim() } : {}),
    })
    if (result.sent) {
      sendNotice.value = sendTo.value.trim()
        ? `Invoice sent to ${sendTo.value.trim()}.`
        : 'Invoice sent to the customer.'
      sendOpen.value = false
    } else {
      sendNotice.value = 'SMTP is not configured, so the invoice email was not sent.'
    }
  } catch (err) {
    sendError.value = err instanceof PortalStaffApiError && err.status === 409
      ? 'Another customer already uses that portal email. Resolve the duplicate first.'
      : describe(err)
  } finally {
    sending.value = false
  }
}

async function save(post: boolean): Promise<void> {
  if (busy.value || (editing.value && lock.blocked.value)) return
  error.value = ''
  notice.value = ''
  const body = payload()
  if (!body) return
  busy.value = true
  try {
    const current = invoice.value
    const saved = editing.value && current
      ? await api.updateInvoice(slug.value, current.id, body, lock.credentials.value)
      : await api.createInvoice(slug.value, body)
    if (post && !saved.journal_entry_id) {
      const posted = await api.runInvoiceAction(slug.value, saved.id, 'post', editing.value ? lock.credentials.value : undefined)
      await router.push({ name: 'sales-invoices-show', params: { ...params.value, id: posted.id } })
    } else {
      await router.push(post
        ? { name: 'sales-invoices-show', params: { ...params.value, id: saved.id } }
        : { name: 'sales-invoices-edit', params: { ...params.value, id: saved.id } })
    }
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function postFromList(row: InvoiceSummary): Promise<void> {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    if (!await lock.begin(slug.value, 'invoices', row.record_id ?? '')) {
      error.value = lock.message.value
      return
    }
    invoice.value = await api.runInvoiceAction(slug.value, row.id, 'post', lock.credentials.value)
    notice.value = `Invoice ${row.invoice_no} posted.`
    const page = await api.listInvoices(slug.value, { page: listPage.value, per_page: 25 })
    rows.value = page.items
    listMeta.value = page.meta ?? null
  } catch (err) {
    error.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}

async function act(action: 'post' | 'void'): Promise<void> {
  const current = invoice.value
  if (busy.value || !current) return
  busy.value = true
  error.value = ''
  try {
    if (!await lock.begin(slug.value, 'invoices', current.record_id ?? '')) {
      error.value = lock.message.value
      return
    }
    invoice.value = await api.runInvoiceAction(slug.value, current.id, action, lock.credentials.value)
    confirming.value = null
    if (action === 'void') {
      await router.push({ name: 'sales-invoices', params: params.value })
    }
  } catch (err) {
    error.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}

async function reconcile(): Promise<void> {
  const current = invoice.value
  if (busy.value || !current) return
  busy.value = true
  error.value = ''
  try {
    const result = await api.reconcileSettled(slug.value, 'invoices', current.id)
    notice.value = result.cents > 0
      ? `Closed ${formatCents(result.cents)} already settled in the ledger.`
      : 'Nothing to close — this balance is still owed in the ledger.'
    invoice.value = await api.getInvoice(slug.value, current.id)
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

function openPayment(): void {
  const current = invoice.value
  if (!current || !options.value) return
  paying.value = true
  payError.value = ''
  payDate.value = options.value.today
  payAmount.value = centsToDecimalString(Math.max(0, balanceOf(current)))
  payDeposit.value = options.value.deposit_accounts[0]?.id ?? null
  payMethod.value = null
  payReference.value = ''
}

async function submitPayment(): Promise<void> {
  const current = invoice.value
  if (!current || !payDeposit.value) {
    payError.value = 'Select the account the money was deposited to.'
    return
  }
  const amount = parseDecimalToCents(payAmount.value)
  if (amount === null || amount <= 0 || amount > balanceOf(current)) {
    payError.value = 'Enter an amount within the invoice balance.'
    return
  }
  busy.value = true
  payError.value = ''
  try {
    const created = await api.createCustomerReceipt(slug.value, {
      contact_id: current.contact_id,
      receipt_date: payDate.value,
      deposit_to_account_id: payDeposit.value,
      ...(payMethod.value ? { payment_method_id: payMethod.value } : {}),
      ...(payReference.value.trim() ? { reference: payReference.value.trim() } : {}),
      amount_cents: amount,
      applications: [{ invoice_id: current.id, amount_cents: amount }],
    })
    const leased = await lock.begin(slug.value, 'customer_receipts', created.record_id ?? '')
    if (!leased) {
      payError.value = lock.message.value
      return
    }
    await api.runCustomerReceiptAction(slug.value, created.id, 'post', lock.credentials.value)
    invoice.value = await api.getInvoice(slug.value, current.id)
    loadMilestones()
    notice.value = 'Payment recorded.'
    paying.value = false
  } catch (err) {
    payError.value = describe(err)
  } finally {
    await lock.release()
    busy.value = false
  }
}

function onRefundSourceChange(): void {
  const payment = invoice.value?.overpayments?.find((row) => row.receipt_id === refundSource.value)
  if (payment) refundAmount.value = centsToDecimalString(payment.remaining_cents)
}

function openRefund(): void {
  const current = invoice.value
  if (!current || !options.value) return
  refunding.value = true
  refundError.value = ''
  refundSource.value = current.overpayments?.[0]?.receipt_id ?? null
  refundMethod.value = 'card'
  refundAmount.value = centsToDecimalString(current.overpayments?.[0]?.remaining_cents ?? 0)
  refundDate.value = options.value.today
  refundDeposit.value = options.value.deposit_accounts[0]?.id ?? null
  refundBank.value = bankAccounts.value[0]?.id ?? null
  refundMethodID.value = null
  refundReference.value = ''
}

async function submitRefund(): Promise<void> {
  const current = invoice.value
  if (!current || !options.value || !refundSource.value) {
    refundError.value = 'Choose the overpayment to refund.'
    return
  }
  const cents = parseDecimalToCents(refundAmount.value)
  if (cents === null || cents <= 0) {
    refundError.value = 'Enter a refund amount greater than zero.'
    return
  }
  busy.value = true
  refundError.value = ''
  try {
    await api.refundInvoice(slug.value, current.id, {
      method: refundMethod.value,
      amount_cents: cents,
      refund_date: refundDate.value,
      refunded_receipt_id: refundSource.value,
      ...(refundMethod.value === 'card' && refundDeposit.value ? { deposit_to_account_id: refundDeposit.value } : {}),
      ...(refundMethod.value === 'cheque' && refundBank.value ? { bank_account_id: refundBank.value } : {}),
      ...(refundMethodID.value ? { payment_method_id: refundMethodID.value } : {}),
      ...(refundReference.value.trim() ? { reference: refundReference.value.trim() } : {}),
    })
    invoice.value = await api.getInvoice(slug.value, current.id)
    notice.value = refundMethod.value === 'cheque' ? 'Draft refund check recorded.' : 'Card refund recorded.'
    refunding.value = false
  } catch (err) {
    refundError.value = describe(err)
  } finally {
    busy.value = false
  }
}
const { scheduleSearch } = useSalesListSearch(applyInvoiceFilters)
</script>

<template>
  <AppShell>
    <RouterLink v-if="!listing" :to="{ name: 'sales-invoices', params }" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline">
      <UiIcon name="chevron-left" /> Invoices
    </RouterLink>
    <UiPageHeader :title="listing ? 'Invoices' : editing ? 'Edit invoice' : form ? 'New invoice' : (invoice ? `Invoice ${invoice.invoice_no}` : 'Invoice')" :description="listing ? 'Customer invoices.' : !form && invoice ? [invoice.contact_name, invoice.invoice_date].filter(Boolean).join(' · ') : undefined">
      <SalesFieldMenu v-if="form && options" prefix="invoice" :options="fieldOptions" :visible="showField"
        :disabled="busy || lock.blocked.value" :read-only="!fieldWrite.canWrite.value || fieldWrite.saving.value" @change="toggleField" />
      <div v-if="listing || (invoice && !form)" class="flex flex-wrap items-center gap-2">
        <RouterLink v-if="listing" :to="`/${slug}/reminders`" data-testid="reminders-link" class="ui-button ui-button-ghost"><UiIcon name="bell-alert" />Reminders</RouterLink>
        <RouterLink v-if="listing" :to="{ name: 'sales-invoices-create', params }" data-testid="new-invoice" :class="primary">
          <UiIcon name="plus" /> New invoice
        </RouterLink>
        <DocumentPrintButton :company="slug" :path="`invoices/${invoice.id}/print`" v-if="invoice && !form" />
      </div>
      <div v-if="invoice && !form" class="flex flex-wrap items-center gap-2">
        <button v-if="invoice.status !== 'voided' && invoice.status !== 'draft' && balanceOf(invoice) > 0 && invoice.status !== 'paid'"
          type="button" :class="primary" :disabled="busy" @click="openPayment">Receive payment</button>
        <button v-if="invoice.overpayments?.length" type="button" data-testid="refund-invoice" :class="primary" :disabled="busy" @click="openRefund">Refund to client</button>
        <UiRowActions label="Actions" text="Actions" testid="invoice-actions-menu">
          <button v-if="invoice.status !== 'voided'" type="button" data-testid="edit-invoice-button" class="ui-menu-item"
          @click="router.push({ name: 'sales-invoices-edit', params: { ...params, id: invoice.id } })">
          Edit
        </button>
          <button v-if="invoice.status !== 'voided' && invoice.status !== 'draft'" type="button" data-testid="send-invoice-email"
          class="ui-menu-item" :disabled="busy" @click="openSend">Send invoice</button>
          <button v-if="(invoice.status === 'posted' || invoice.status === 'partial') && balanceOf(invoice) > 0"
          type="button" class="ui-menu-item" :disabled="busy" @click="reconcile">Close settled balance</button>
          <button v-if="invoice.status !== 'voided' && invoice.status !== 'draft' && balanceOf(invoice) > 0 && invoice.status !== 'paid'"
          type="button" class="ui-menu-item" :disabled="busy" @click="router.push({ name: 'credit-memos-create', params, query: { invoice: String(invoice.id) } })">
          Credit memo
        </button>
          <button v-if="invoice.status === 'draft'" type="button" class="ui-menu-item" :disabled="busy" @click="act('post')">Post</button>
          <button v-if="invoice.status !== 'voided' && invoice.status !== 'draft'" type="button" data-testid="void-invoice-button"
          class="ui-menu-item" :disabled="busy" @click="confirming = 'void'">Void</button>
        </UiRowActions>
      </div>
    </UiPageHeader>
    <Notice kind="error" class="mt-4" :message="error" />
    <Notice kind="status" class="mt-4" :message="notice" />
    <p v-if="loading" class="mt-5 text-sm text-muted-foreground" role="status">Loading invoices…</p>

    <section v-else-if="listing" class="mt-5">
      <div class="mb-4 flex flex-wrap gap-3">
        <input v-model="search" type="search" aria-label="Search invoices" placeholder="Search invoice # or customer…" :class="field" class="max-w-sm" @input="scheduleSearch">
        <select v-model="status" aria-label="Filter by status" :class="field" class="max-w-40" @change="applyInvoiceFilters">
          <option value="">All statuses</option>
          <option value="draft">Draft</option>
          <option value="posted">Posted</option>
          <option value="partial">Partial</option>
          <option value="paid">Paid</option>
          <option value="void">Void</option>
        </select>
      </div>
      <div v-if="visibleRows.length" class="ui-card sales-card-list">
        <table role="table" class="ui-table" data-testid="invoice-table">
          <thead role="rowgroup" class="bg-muted"><tr role="row">
            <th role="columnheader" class="p-3">Date</th>
            <th role="columnheader" class="p-3 whitespace-nowrap">Invoice #</th>
            <th role="columnheader" class="p-3">Customer</th>
            <th role="columnheader" class="p-3">Due</th>
            <th role="columnheader" class="p-3 text-right">Total</th>
            <th role="columnheader" class="p-3 text-right">Balance</th>
            <th role="columnheader" class="p-3">Status</th>
            <th role="columnheader" class="p-3 text-right">Paid</th>
            <th role="columnheader" class="p-3">Actions</th>
          </tr></thead>
          <tbody role="rowgroup">
            <tr role="row" v-for="row in visibleRows" :key="row.id" class="border-t border-border align-top" :data-testid="`invoice-row-${row.id}`">
              <td role="cell" data-card="detail" class="p-3 whitespace-nowrap">{{ row.invoice_date }}</td>
              <td role="cell" data-card="title" class="p-3 font-medium">
                <RouterLink class="text-primary hover:underline whitespace-nowrap" :to="{ name: 'sales-invoices-show', params: { ...params, id: row.id } }">
                  {{ row.invoice_no }}
                </RouterLink>
              </td>
              <td role="cell" data-card="customer" class="p-3">{{ row.contact_name || row.contact_id }}</td>
              <td role="cell" data-card="detail" class="p-3 whitespace-nowrap"><span class="lg:hidden">Due </span>{{ row.due_date }}</td>
              <td role="cell" data-card="amount" class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(row.total_cents) }}</td>
              <td role="cell" data-card="amount" class="p-3 whitespace-nowrap text-right tabular-nums"><span class="mr-1 text-xs text-muted-foreground lg:hidden">Bal</span>{{ formatCents(balanceOf(row)) }}</td>
              <td role="cell" data-card="badge" class="p-3">
                <UiBadge :data-testid="`invoice-status-${row.id}`" :tone="row.status === 'draft' ? 'warning' : row.status === 'posted' ? 'info' : row.status === 'partial' ? 'indigo' : row.status === 'paid' ? 'positive' : 'neutral'">{{ statusText(row.status) }}</UiBadge>
              </td>
              <td role="cell" data-card="secondary" class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(row.amount_paid_cents) }}</td>
              <td role="cell" data-card="wide" class="p-3 text-right">
                <UiRowActions v-if="row.status === 'draft' || row.status === 'posted' || row.status === 'partial'" :label="`Actions for ${row.invoice_no}`" testid="invoice-row-actions">
                  <button v-if="row.status === 'draft'" type="button" :data-testid="`post-invoice-${row.id}`" class="ui-menu-item"
                    :disabled="busy" @click="postFromList(row)">Post</button>
                  <button v-if="row.status === 'posted' || row.status === 'partial'" type="button" :data-testid="`receive-invoice-${row.id}`" class="ui-menu-item"
                    :disabled="busy" @click="router.push({ name: 'receipts-create', params, query: { invoice: String(row.id) } })">Receive</button>
                  <button v-if="row.status === 'posted' || row.status === 'partial'" type="button" :data-testid="`void-invoice-${row.id}`" class="ui-menu-item"
                    :disabled="busy" @click="router.push({ name: 'sales-invoices-show', params: { ...params, id: row.id } })">Void</button>
                </UiRowActions>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="ui-card px-4 py-8 text-center text-sm text-muted-foreground">No invoices yet.</p>

      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="loading"
        @change="changeInvoicePage"
      />
    </section>

    <form v-else-if="form && options" class="mt-5 space-y-5" data-testid="invoice-form" @submit.prevent="save(false)">
      <Notice kind="status" :message="lock.message.value" />
      <fieldset :disabled="busy || lock.blocked.value" class="min-w-0 space-y-5">
        <div class="grid gap-4 md:grid-cols-2">
          <label class="space-y-1 text-sm">Customer
            <UiContactCombo id="invoice-customer" v-model="customer" data-testid="invoice-customer" :required="!newCustomerName.trim()" :class="field" @change="chooseCustomer"
              :options="comboOptions(options.customers, (row) => ({ value: row.id, label: row.display_name }), { value: null, label: 'Select a customer' })" v-model:new-name="newCustomerName" new-name-testid="invoice-new-customer" create-label="customer" placeholder="Search or type to add a new customer…"
            />
          </label>
          <label class="space-y-1 text-sm">Invoice #
            <input id="invoice-number" v-model="number" data-testid="invoice-number" maxlength="40" :class="field">
          </label>
          <label class="space-y-1 text-sm">Date
            <input id="invoice-date" v-model="date" data-testid="invoice-date" type="date" required :class="field">
          </label>
          <label class="space-y-1 text-sm">Due date
            <input id="invoice-due" v-model="dueDate" data-testid="invoice-due" type="date" required :class="field">
          </label>
          <label v-if="showField('show_terms')" class="space-y-1 text-sm">Terms
            <select v-model.number="terms" data-testid="invoice-terms" :class="field" @change="applyDueDate">
              <option :value="null">None</option>
              <option v-for="row in options.terms" :key="row.id" :value="row.id">{{ row.name }}</option>
            </select>
          </label>
          <label v-if="options.form_styles?.length" class="space-y-1 text-sm">
            Form style
            <select v-model.number="formStyleID" data-testid="invoice-form-style" :class="field">
              <option :value="null">Company default</option>
              <option v-for="row in options.form_styles" :key="row.id" :value="row.id">{{ row.name }}</option>
            </select>
          </label>
          <label v-if="!editing && showField('show_template') && options.show_template !== false && activeTemplates.length" class="space-y-1 text-sm">
            Template
            <select v-model.number="templateID" data-testid="invoice-template-picker" :class="field" @change="applyTemplate">
              <option :value="null">No template</option>
              <option v-for="row in activeTemplates" :key="row.id" :value="row.id">
                {{ row.name }}<span v-if="!row.is_active"> (inactive)</span>
              </option>
            </select>
          </label>
          <label v-if="companyFeatures.enabled('features_employees') && showField('show_sales_rep')" class="space-y-1 text-sm">Sales rep
            <select v-model.number="salesRep" :class="field">
              <option :value="null">None</option>
              <option v-for="row in options.sales_reps" :key="row.id" :value="row.id">{{ row.name }}</option>
            </select>
          </label>
          <label v-if="showField('show_customer_po')" class="space-y-1 text-sm">Customer PO #
            <input v-model="customerPO" maxlength="100" :class="field">
          </label>
          <label v-if="showField('show_ship_date')" class="space-y-1 text-sm">Ship date
            <input v-model="shipDate" type="date" data-testid="invoice-ship-date" :class="field">
          </label>
          <label v-if="showField('show_ship_via')" class="space-y-1 text-sm">Ship via
            <input v-model="shipVia" maxlength="255" data-testid="invoice-ship-via" :class="field">
          </label>
          <label v-if="showField('show_fob')" class="space-y-1 text-sm">FOB
            <input v-model="fob" maxlength="255" data-testid="invoice-fob" :class="field">
          </label>
          <label v-if="showField('show_tracking_no')" class="space-y-1 text-sm">Tracking #
            <input v-model="trackingNo" maxlength="255" data-testid="invoice-tracking-no" :class="field">
          </label>
          <label v-if="showField('show_document_discount')" class="space-y-1 text-sm">Document discount %
            <input v-model="documentDiscountPct" inputmode="decimal" data-testid="invoice-document-discount-pct" :class="field">
          </label>
        </div>
          <label v-if="showField('show_memo')" class="block space-y-1 text-sm">Memo
            <input id="invoice-memo" v-model="memo" data-testid="invoice-memo" :class="field">
          </label>
          <label v-if="showField('show_customer_message')" class="block space-y-1 text-sm">Message displayed on invoice
            <textarea v-model="customerMessage" rows="2" data-testid="invoice-customer-message" :class="field"></textarea>
          </label>

        <div class="space-y-3">
          <SalesLineTable :company="slug" layout="invoice-lines" @add-line="addLine">
            <thead role="rowgroup" class="bg-muted">
              <tr role="row">
                <SalesLineHeading column="item" v-if="showField('show_item_column')">Item</SalesLineHeading>
                <th scope="col" role="columnheader" data-col-flex>Description</th>
                <SalesLineHeading column="service-date" v-if="showField('show_service_date_column')">Service date</SalesLineHeading>
                <SalesLineHeading column="account" v-if="showField('show_account_column')">Account</SalesLineHeading>
                <SalesLineHeading column="qty" v-if="showField('show_qty_column')" numeric>Qty</SalesLineHeading>
                <SalesLineHeading column="unit-price" numeric>Unit price</SalesLineHeading>
                <SalesLineHeading column="discount" v-if="showField('show_discount_column')" numeric>Disc %</SalesLineHeading>
                <SalesLineHeading column="markup" v-if="showField('show_markup_column')" numeric>Markup %</SalesLineHeading>
                <SalesLineHeading column="tax" v-if="showField('show_tax_column')">Tax</SalesLineHeading>
                <SalesLineHeading column="class" v-if="showField('show_class_column') && companyFeatures.enabled('features_classes')">Class</SalesLineHeading>
                <SalesLineHeading column="location" v-if="showField('show_location_column') && companyFeatures.enabled('features_locations')">Location</SalesLineHeading>
                <SalesLineHeading column="amount" numeric>Amount</SalesLineHeading>
                <th scope="col" role="columnheader" class="sales-col-actions"><span class="sr-only">Line actions</span></th>
              </tr>
            </thead>
            <tbody v-for="(line, index) in lines" :key="line.key" data-testid="invoice-line" role="rowgroup">
              <tr role="row" class="sales-line-primary" data-line-row>
                <td role="cell" v-if="showField('show_item_column')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Item</span>
                    <UiItemCombo v-model="line.item_id" data-testid="invoice-line-item" :class="field" @change="chooseItem(line)"
                      :options="comboOptions(catalogItems, (item) => ({ value: item.id, label: item.name }), { value: null, label: 'No item' })" placeholder="Search items…"
                    />
                  </label>
                </td>
                <td role="cell" data-line-description>
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Description</span>
                    <input v-model="line.description" data-testid="invoice-line-description" :class="field">
                  </label>
                </td>
                <td role="cell" v-if="showField('show_service_date_column')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Service date</span>
                    <input aria-label="Service date" v-model="line.service_date" type="date" data-testid="invoice-line-service-date" :class="field">
                  </label>
                </td>
                <td role="cell" v-if="showField('show_account_column')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Account</span>
                    <UiAccountCombo v-model="line.account_id" data-testid="invoice-line-account" :class="field" @change="chooseAccount(line)"
                      :options="comboOptions(incomeAccounts, (account) => ({ value: account.id, label: `${account.code} · ${account.name}` }), { value: null, label: 'Select an account', disabled: true })" placeholder="Search accounts…"
                    />
                  </label>
                </td>
                <td role="cell" v-if="showField('show_qty_column')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Quantity</span>
                    <input v-model="line.quantity" data-testid="invoice-line-quantity" inputmode="decimal" :class="field" class="text-right tabular-nums">
                  </label>
                </td>
                <td role="cell">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Unit price</span>
                    <input v-model="line.unit_price" data-testid="invoice-line-unit-price" inputmode="decimal" :class="field" class="text-right tabular-nums">
                  </label>
                </td>
                <td role="cell" v-if="showField('show_discount_column')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Disc %</span>
                    <input aria-label="Disc %" v-model="line.discount_pct" data-testid="invoice-line-discount-pct" inputmode="decimal" :class="field">
                  </label>
                </td>
                <td role="cell" v-if="showField('show_markup_column')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Markup %</span>
                    <input aria-label="Markup %" v-model="line.markup_pct" data-testid="invoice-line-markup-pct" inputmode="decimal" :class="field">
                  </label>
                </td>
                <td role="cell" v-if="showField('show_tax_column')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Tax</span>
                    <UiCombo v-model="line.tax_code_id" data-testid="invoice-line-tax-code" :class="field"
                      :options="comboOptions(options.tax_codes, (code) => ({ value: code.id, label: `${code.code} · ${code.rate}%` }), { value: null, label: 'None' })" placeholder="Search tax codes…"
                    />
                  </label>
                  <details class="mt-1 text-xs">
                    <summary class="cursor-pointer text-muted-foreground">Tax details</summary>
                    <div class="mt-1 space-y-2">
                      <label v-if="showField('show_tax_column')" class="block min-w-0 text-xs">Tax amount (uncoded)
                        <input v-model="line.tax" data-testid="invoice-line-tax" inputmode="decimal" :class="field">
                      </label>
                      <label v-if="showField('show_tax_column')" class="block min-w-0 text-xs">Second tax
                        <UiCombo v-model="line.secondary_tax_code_id" data-testid="invoice-line-secondary-tax" :class="field"
                          :options="comboOptions(options.tax_codes, (code) => ({ value: code.id, label: `${code.code} · ${code.rate}%` }), { value: null, label: 'None' })" placeholder="Search tax codes…"
                        />
                      </label>
                    </div>
                  </details>
                </td>
                <td role="cell" v-if="showField('show_class_column') && companyFeatures.enabled('features_classes')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Class</span>
                    <select aria-label="Class" v-model.number="line.class_id" data-testid="invoice-line-class" :class="field">
                        <option :value="null">None</option>
                        <option v-for="row in options.classes" :key="row.id" :value="row.id">{{ row.name }}</option>
                      </select>
                  </label>
                </td>
                <td role="cell" v-if="showField('show_location_column') && companyFeatures.enabled('features_locations')">
                  <label class="block min-w-0 text-sm">
                    <span class="sales-line-label">Location</span>
                    <select aria-label="Location" v-model.number="line.location_id" data-testid="invoice-line-location" :class="field">
                        <option :value="null">None</option>
                        <option v-for="row in options.locations" :key="row.id" :value="row.id">{{ row.name }}</option>
                      </select>
                  </label>
                </td>
                <td role="cell" class="whitespace-nowrap text-right"><output class="text-sm tabular-nums" data-testid="invoice-line-total">{{ formatCents(lineTotal(line)) }}</output></td>
                <td role="cell" class="text-right"><button v-if="lines.length > 1" type="button" data-testid="remove-invoice-line" class="ui-button ui-button-ghost ui-button-icon ui-button-sm" @click="removeLine(index)" tabindex="-1" aria-label="Remove line"><UiIcon name="x-mark" /></button></td>
              </tr>
              <tr role="row" class="sales-line-details">
                <td role="cell" :colspan="4 + Number(showField('show_item_column')) + Number(showField('show_service_date_column')) + Number(showField('show_account_column')) + Number(showField('show_qty_column')) + Number(showField('show_discount_column')) + Number(showField('show_markup_column')) + Number(showField('show_tax_column')) + Number(showField('show_class_column') && companyFeatures.enabled('features_classes')) + Number(showField('show_location_column') && companyFeatures.enabled('features_locations'))">
                  <div class="grid gap-2 sm:grid-cols-3 xl:grid-cols-6">
                    <label class="block min-w-0 text-xs text-muted-foreground">Fund
                      <select v-model.number="line.fund_id" data-testid="invoice-line-fund" :class="field">
                        <option :value="null">None</option>
                        <option v-for="row in options.funds" :key="row.id" :value="row.id">{{ row.name }}</option>
                      </select>
                    </label>
                  </div>
                </td>
              </tr>
            </tbody>
          </SalesLineTable>
          <div class="sales-totals flex flex-wrap items-center justify-between gap-3">
            <button type="button" data-testid="add-invoice-line" :class="button" @click="addLine">Add line</button>
            <div class="flex flex-wrap gap-x-4 gap-y-1 text-sm" data-testid="invoice-totals">
              <span>Subtotal: <span class="font-mono tabular-nums" data-testid="invoice-subtotal">{{ formatCents(totals.subtotal) }}</span></span>
              <span>Tax: <span class="font-mono tabular-nums" data-testid="invoice-tax">{{ formatCents(totals.tax) }}</span></span>
              <span v-if="totals.discount">Discount: <span class="font-mono tabular-nums" data-testid="invoice-document-discount">{{ formatCents(totals.discount) }}</span></span>
              <span>Total: <span class="font-mono font-semibold tabular-nums" data-testid="invoice-total">{{ formatCents(totals.total) }}</span></span>
            </div>
          </div>
        </div>

        <div class="flex flex-wrap gap-2">
          <button v-if="!invoice?.journal_entry_id" type="submit" data-testid="save-invoice" :class="button">Save draft</button>
          <button type="button" :class="primary" :disabled="busy" @click="save(true)">
            {{ invoice?.journal_entry_id ? 'Save changes' : 'Post invoice' }}
          </button>
          <RouterLink :to="invoice ? { name: 'sales-invoices-show', params: { ...params, id: invoice.id } } : { name: 'sales-invoices', params }" :class="button">
            Cancel
          </RouterLink>
        </div>
      </fieldset>
    </form>

    <section v-else-if="invoice" class="mt-5 space-y-4">
      <dl class="grid grid-cols-2 gap-3 rounded-lg border border-border p-4 text-sm sm:grid-cols-4">
        <div><dt class="text-muted-foreground">Customer</dt><dd>{{ invoice.contact_name || invoice.contact_id }}</dd></div>
        <div><dt class="text-muted-foreground">Date</dt><dd>{{ invoice.invoice_date }}</dd></div>
        <div><dt class="text-muted-foreground">Due</dt><dd>{{ invoice.due_date }}</dd></div>
        <div><dt class="text-muted-foreground">Status</dt><dd class="capitalize">{{ documentStatusLabel(invoice.status) }}</dd></div>
        <div v-if="invoice.sales_rep_id"><dt class="text-muted-foreground">Sales rep</dt><dd>{{ invoice.sales_rep_name || invoice.sales_rep_id }}</dd></div>
        <div v-if="invoice.terms_id"><dt class="text-muted-foreground">Terms</dt><dd>{{ invoice.terms_name || invoice.terms_id }}</dd></div>
        <div v-if="invoice.customer_po"><dt class="text-muted-foreground">Customer PO</dt><dd>{{ invoice.customer_po }}</dd></div>
        <div v-if="invoice.ship_date"><dt class="text-muted-foreground">Ship date</dt><dd>{{ invoice.ship_date }}</dd></div>
        <div v-if="invoice.ship_via"><dt class="text-muted-foreground">Ship via</dt><dd>{{ invoice.ship_via }}</dd></div>
        <div v-if="invoice.fob"><dt class="text-muted-foreground">FOB</dt><dd>{{ invoice.fob }}</dd></div>
        <div v-if="invoice.tracking_no"><dt class="text-muted-foreground">Tracking #</dt><dd>{{ invoice.tracking_no }}</dd></div>
      </dl>
      <p v-if="invoice.customer_message" class="whitespace-pre-wrap rounded-lg border border-border bg-muted p-4 text-sm" data-testid="invoice-customer-message-text">
        {{ invoice.customer_message }}
      </p>
      <p v-if="invoice.memo" class="whitespace-pre-wrap text-sm text-muted-foreground">{{ invoice.memo }}</p>

      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted"><tr>
            <th class="p-3">Description</th><th class="p-3">Service date</th><th class="p-3">Account</th>
            <th class="p-3 text-right">Qty</th><th class="p-3 text-right">Unit</th>
            <th class="p-3 text-right">Tax</th><th class="p-3 text-right">Total</th>
          </tr></thead>
          <tbody>
            <tr v-for="line in invoice.lines" :key="line.id" class="border-t border-border">
              <td class="p-3">{{ line.description }}</td>
              <td class="p-3">{{ line.service_date || '—' }}</td>
              <td class="p-3">{{ accountName(line.account_id) }}</td>
              <td class="p-3 text-right">{{ line.quantity }}</td>
              <td class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(line.unit_price_cents) }}</td>
              <td class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(line.line_tax_cents + (line.secondary_tax_cents ?? 0)) }}</td>
              <td class="p-3 whitespace-nowrap text-right tabular-nums">{{ formatCents(line.line_total_cents) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <dl class="ml-auto grid max-w-xs grid-cols-2 gap-2 text-sm tabular-nums">
        <dt>Subtotal</dt><dd class="text-right">{{ formatCents(invoice.subtotal_cents) }}</dd>
        <dt>Tax</dt><dd class="text-right">{{ formatCents(invoice.tax_cents) }}</dd>
        <template v-if="invoice.document_discount_cents"><dt>Discount</dt><dd class="text-right">-{{ formatCents(invoice.document_discount_cents) }}</dd></template>
        <dt class="font-semibold">Total</dt><dd class="text-right font-semibold">{{ formatCents(invoice.total_cents) }}</dd>
        <dt>Paid</dt><dd class="text-right">{{ formatCents(invoice.amount_paid_cents) }}</dd>
        <dt class="font-semibold">Balance due</dt><dd class="text-right font-semibold">{{ formatCents(balanceOf(invoice)) }}</dd>
      </dl>

      <div v-if="invoice.status !== 'voided'" class="rounded-lg border border-border" data-testid="payment-schedule">
        <div class="flex items-center justify-between border-b border-border bg-muted px-4 py-2">
          <h2 class="font-semibold">Payment schedule</h2>
          <button type="button" :class="button" :disabled="busy" data-testid="edit-schedule" @click="scheduleEditing = !scheduleEditing">Edit</button>
        </div>
        <div v-if="!scheduleEditing" class="p-4">
          <table v-if="invoice.payment_schedule?.requests?.length" class="ui-table">
            <tbody>
              <tr v-for="row in invoice.payment_schedule.requests" :key="row.id" class="border-t border-border" data-testid="schedule-row">
                <td class="px-2 py-2">{{ row.label }}</td>
                <td class="px-2 py-2 text-muted-foreground whitespace-nowrap">{{ row.due_date || '' }}</td>
                <td class="px-2 py-2 whitespace-nowrap text-right font-mono tabular-nums">{{ formatCents(row.amount_cents) }}</td>
                <td class="px-2 py-2 text-right">
                  <span :class="row.status === 'paid' ? 'text-green-700' : row.status === 'cancelled' ? 'text-muted-foreground' : 'text-amber-700'">{{ documentStatusLabel(row.status) }}</span>
                </td>
              </tr>
            </tbody>
          </table>
          <p v-else class="text-sm text-muted-foreground">No payment schedule. Add deposit or progress milestones for this invoice.</p>
        </div>
        <div v-else class="space-y-3 p-4">
          <p v-if="scheduleError" class="text-sm text-red-600" data-testid="schedule-error">{{ scheduleError }}</p>
          <div v-for="(milestone, index) in milestones" :key="milestone.key" class="grid grid-cols-1 gap-2 sm:grid-cols-12" data-testid="milestone-edit-row">
            <input v-model="milestone.label" placeholder="e.g. 50% deposit" :class="[field, 'sm:col-span-4']">
            <select v-model="milestone.type" :class="[field, 'sm:col-span-3']">
              <option value="percent">Percentage</option>
              <option value="fixed">Fixed amount</option>
            </select>
            <input v-model="milestone.value" :placeholder="milestone.type === 'percent' ? '50' : '0.00'" :class="[field, 'sm:col-span-2']">
            <input v-model="milestone.due_date" type="date" :class="[field, 'sm:col-span-2']">
            <button type="button" :class="[button, 'sm:col-span-1']" data-testid="remove-milestone" @click="removeMilestone(index)">Remove</button>
          </div>
          <div class="flex items-center gap-2">
            <button type="button" :class="button" data-testid="add-milestone" @click="addMilestone">Add milestone</button>
            <button type="button" :class="primary" :disabled="busy" data-testid="save-schedule" @click="savePaymentSchedule">Save schedule</button>
          </div>
        </div>
      </div>

      <div v-if="invoice.payments?.length || invoice.overpayments?.length" class="space-y-3 rounded-lg border border-border p-4">
        <div v-if="invoice.payments?.length">
          <h2 class="font-semibold">Payments</h2>
          <ul class="mt-2 space-y-1 text-sm">
            <li v-for="payment in invoice.payments" :key="payment.application_id" class="flex justify-between">
              <RouterLink class="text-primary hover:underline" :to="{ name: 'receipts-show', params: { ...params, id: payment.receipt_id } }">
                {{ payment.receipt_no }} · {{ payment.receipt_date }}<span v-if="payment.payment_method"> · {{ payment.payment_method }}</span>
              </RouterLink>
              <span class="tabular-nums">{{ formatCents(payment.amount_cents) }}</span>
            </li>
          </ul>
        </div>
        <div v-if="invoice.overpayments?.length">
          <h2 class="font-semibold">Overpayment (customer credit)</h2>
          <p class="text-sm text-muted-foreground">Refund it to the client, or apply it to another invoice from the receipt.</p>
          <ul class="mt-2 space-y-1 text-sm">
            <li v-for="payment in invoice.overpayments" :key="payment.receipt_id" class="flex justify-between">
              <RouterLink class="text-primary hover:underline" :to="{ name: 'receipts-show', params: { ...params, id: payment.receipt_id } }">
                {{ payment.receipt_no }} · {{ payment.receipt_date }}<span v-if="payment.payment_method"> · {{ payment.payment_method }}</span>
              </RouterLink>
              <span class="tabular-nums">{{ formatCents(payment.remaining_cents) }}</span>
            </li>
          </ul>
        </div>
      </div>



      <UiModal v-if="paying && options" :open="true" label="Receive payment" class="max-w-xl" @close="paying = false">
        <form class="space-y-4 p-5 sm:p-6" @submit.prevent="submitPayment">
        <h2 class="font-semibold">Receive payment</h2>
        <Notice v-if="payError" kind="error" :message="payError" />
        <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <label class="text-sm">Date
            <input v-model="payDate" type="date" required :class="field">
          </label>
          <label class="text-sm">Amount
            <input v-model="payAmount" inputmode="decimal" required :class="field">
          </label>
          <label class="text-sm">Deposit to
            <UiAccountCombo v-model="payDeposit" required :class="field"
              :options="comboOptions(depositAccounts, (account) => ({ value: account.id, label: `${account.code} · ${account.name}` }))" placeholder="Search accounts…"
            />
          </label>
          <label class="text-sm">Payment method
            <select v-model.number="payMethod" :class="field">
              <option :value="null">None</option>
              <option v-for="row in options.payment_methods" :key="row.id" :value="row.id">{{ row.name }}</option>
            </select>
          </label>
          <label class="text-sm">Reference
            <input v-model="payReference" :class="field">
          </label>
        </div>
        <div class="flex gap-2">
          <button type="submit" :class="primary" :disabled="busy">Record payment</button>
          <button type="button" :class="button" @click="paying = false">Cancel</button>
        </div>
      </form>
      </UiModal>

      <UiModal v-if="refunding && options" :open="true" label="Refund to client" class="max-w-xl" @close="refunding = false">
        <form data-testid="refund-form" class="space-y-4 p-5 sm:p-6" @submit.prevent="submitRefund">
            <h2 class="font-semibold">Refund to client</h2>
            <p v-if="invoice.overpayments?.find(payment => payment.receipt_id === refundSource)?.stripe_source" class="rounded-md border border-border bg-muted p-3 text-sm" data-testid="refund-stripe-note">
              This payment came through Stripe. Issue the refund in your Stripe Dashboard as well as recording it here.
            </p>
            <Notice v-if="refundError" kind="error" :message="refundError" />
            <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <label class="text-sm">From payment
                <select v-model.number="refundSource" required :class="field" @change="onRefundSourceChange">
                  <option v-for="payment in invoice.overpayments" :key="payment.receipt_id" :value="payment.receipt_id">
                    {{ payment.receipt_no }} — {{ formatCents(payment.remaining_cents) }} credit
                  </option>
                </select>
              </label>
              <label class="text-sm">Method
                <select v-model="refundMethod" :class="field">
                  <option value="card">Card</option>
                  <option value="cheque">Check</option>
                </select>
              </label>
              <label class="text-sm">Amount
                <input v-model="refundAmount" inputmode="decimal" required :class="field">
              </label>
              <label class="text-sm">Date
                <input v-model="refundDate" type="date" required :class="field">
              </label>
              <label v-if="refundMethod === 'card'" class="text-sm">Refund from
                <UiAccountCombo v-model="refundDeposit" required :class="field"
                  :options="comboOptions(depositAccounts, (account) => ({ value: account.id, label: `${account.code} · ${account.name}` }))" placeholder="Search accounts…"
                />
              </label>
              <label v-if="refundMethod === 'cheque'" class="text-sm">Bank account
                <UiAccountCombo v-model="refundBank" required :class="field"
                  :options="comboOptions(bankAccounts, (account) => ({ value: account.id, label: `${account.code} · ${account.name}` }))" placeholder="Search accounts…"
                />
              </label>
              <label class="text-sm">Payment method
                <select v-model.number="refundMethodID" :class="field">
                  <option :value="null">None</option>
                  <option v-for="row in options.payment_methods" :key="row.id" :value="row.id">{{ row.name }}</option>
                </select>
              </label>
            </div>
            <div class="flex gap-2">
              <button type="submit" :class="primary" :disabled="busy">Record refund</button>
              <button type="button" :class="button" @click="refunding = false">Cancel</button>
            </div>
          </form>
      </UiModal>

      <div v-if="confirming === 'void'" class="space-y-3 rounded-lg border border-destructive bg-danger-bg p-4 text-sm" data-testid="invoice-void-confirm">
        <p>Void invoice {{ invoice.invoice_no }}? A reversing GL entry will be posted.</p>
        <div class="flex gap-2">
          <button type="button" data-testid="invoice-void-yes" :class="button" :disabled="busy" @click="act('void')">Void invoice</button>
          <button type="button" data-testid="invoice-void-no" :class="button" :disabled="busy" @click="confirming = null">Cancel</button>
        </div>
      </div>

      <UiModal v-if="sendOpen" :open="true" label="Send invoice to client" class="max-w-lg" @close="sendOpen = false">
      <form class="space-y-4 p-5 sm:p-6" data-testid="send-invoice-form" @submit.prevent="sendInvoice">
        <h2 class="font-semibold">Send invoice to client</h2>
        <p class="text-sm text-muted-foreground">They get a portal link and the invoice PDF attached.</p>
        <Notice v-if="sendError" kind="error" :message="sendError" />
        <div class="grid gap-3 sm:grid-cols-2">
          <label class="text-sm">To
            <input v-model="sendTo" data-testid="send-invoice-to" :class="field">
          </label>
          <label class="text-sm">CC
            <input v-model="sendCc" data-testid="send-invoice-cc" :class="field">
          </label>
          <label class="text-sm">BCC
            <input v-model="sendBcc" data-testid="send-invoice-bcc" :class="field">
          </label>
        </div>
        <label class="flex items-center gap-2 text-sm">
          <input v-model="sendCcSelf" type="checkbox" data-testid="send-invoice-cc-self">
          CC my business email
        </label>
        <label class="block text-sm">Message
          <textarea v-model="sendMessage" rows="4" data-testid="send-invoice-message" :class="field"></textarea>
        </label>
        <div class="flex gap-2">
          <button type="submit" :class="primary" :disabled="sending" data-testid="send-invoice-submit">Send</button>
          <button type="button" :class="button" @click="sendOpen = false">Cancel</button>
        </div>
      </form>
      </UiModal>
      <p v-if="sendNotice" class="text-sm" data-testid="send-invoice-notice">{{ sendNotice }}</p>

      <AttachmentsPanel :slug="slug" document-type="invoice" :document-id="invoice.id" />
    </section>
  </AppShell>
</template>
