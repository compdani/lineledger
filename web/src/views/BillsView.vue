<script setup lang="ts">
import { tabToAddLine } from '@/documents/lineEditor'
import PurchaseTotals from '@/documents/PurchaseTotals.vue'
import { useLiveSearch } from '@/documents/liveSearch'
import UiModal from '@/components/ui/UiModal.vue'
import UiRowActions from '@/components/ui/UiActionMenu.vue'
import { billStatusTone } from '@/format'
import UiDocumentListCard from '@/components/ui/UiDocumentListCard.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiTaxCombo from '@/components/ui/UiTaxCombo.vue'
import UiItemCombo from '@/components/ui/UiItemCombo.vue'
import UiContactCombo from '@/components/ui/UiContactCombo.vue'
import UiAccountCombo from '@/components/ui/UiAccountCombo.vue'
import UiCombo from '@/components/ui/UiCombo.vue'
import { usableDefaultTaxPair } from '@/documents/taxDefaults'
import { formAccountOptions, type FormAccountOption, formReferenceOptions, formContactOptions, type FormContactOption } from '@/reference/api'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import NewContactField from '@/components/NewContactField.vue'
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
import { attachmentsApi } from '@/attachments/api'
import type { EditLocksApi } from '@/editlock/api'
import { useRecordActionLease } from '@/editlock/useRecordActionLease'
import Notice from '@/components/Notice.vue'
import { contactsApi, type ContactRecord, type ContactsApi } from '@/contacts/api'
import {
  DocumentsApiError,
  documentsApi,
  type BillResult,
  type BillOptions,
  type BillSummary,
  type BillWritePayload,
  type DocumentsApi,
} from '@/documents/api'
import {
  blankPurchaseLine,
  buildBillPayload,
  purchaseLineAmounts,
  purchaseLineFromResult,
  prunePurchaseOverrides,
  type PurchaseLineForm,
  type PurchaseTaxCode,
  purchaseDefaultTaxCodeId,
} from '@/documents/purchaseDocumentForm'
import {
  type ClassificationRow,
  type ItemRow,
  type LocationRow,
  type PaymentTermRow,
  type ReferenceListsApi,
} from '@/reference/api'

const props = defineProps<{
  locks?: EditLocksApi
  api?: DocumentsApi
  contacts?: Pick<ContactsApi, 'listContacts'>
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  taxCodesApi?: Pick<ReferenceListsApi, 'get'>
}>()

const api = props.api ?? documentsApi
const directory = props.contacts ?? contactsApi
const referenceLists = props.taxCodesApi ?? formReferenceOptions('bills', () => route.params.id)
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const companyFeatures = useCompanyFeatures(slug)
void companyFeatures.load()
const buttonClass = 'rounded-md border border-border bg-card px-3 py-2 text-sm font-medium disabled:opacity-60'

type LineDraft = PurchaseLineForm

let nextLineKey = 0

function blankLine(): LineDraft {
  nextLineKey += 1
  return blankPurchaseLine(nextLineKey)
}

const bills = ref<BillSummary[]>([])
const billRecord = ref<BillResult | null>(null)
const billOptions = ref<BillOptions | null>(null)
const mode = computed(() => String(route.name))
const detail = computed(() => mode.value === 'purchases-bills-show')
const formMode = computed(
  () => mode.value === 'purchases-bills-create' || mode.value === 'purchases-bills-edit',
)
const editingBill = ref<BillResult | null>(null)
interface BillItemRow extends ItemRow {
  description?: string
  expense_account_id?: number
  income_account_id?: number
  default_price_cents?: number
  default_tax_code_id?: number
  default_secondary_tax_code_id?: number
}

const vendors = ref<FormContactOption[]>([])
const accounts = ref<FormAccountOption[]>([])
const classOptions = ref<ClassificationRow[]>([])
const locationOptions = ref<LocationRow[]>([])
const taxCodeOptions = ref<PurchaseTaxCode[]>([])
const itemOptions = ref<BillItemRow[]>([])
const termOptions = ref<PaymentTermRow[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const { lock, withLease } = useRecordActionLease({
  locks: props.locks,
  onBlocked: (message) => {
    errorText.value = message
  },
})
const statusText = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const lastPayment = ref<{ company: string; id: number }>()

const formOpen = ref(false)
const formVendor = ref<number | null>(null)
const formNewVendor = ref('')
const formNumber = ref('')
const formReference = ref('')
const formDate = ref(todayDateString())
const formDueDate = ref(todayDateString())
const formMemo = ref('')
const formTerms = ref<number | null>(null)
const formLines = ref<LineDraft[]>([blankLine()])
const formError = ref('')
const pendingAttachments = ref<File[]>([])
const duplicateWarning = ref(false)
const duplicateAck = ref(false)
const pendingDuplicateAction = ref<'draft' | 'post' | null>(null)

const pendingVoid = ref<BillSummary | null>(null)

const paymentFor = ref<BillSummary | null>(null)
const paymentVendor = ref<number | null>(null)
const homeCurrency = ref('')
const paymentDate = ref(todayDateString())
const paymentAmount = ref('')
const paymentAccount = ref<number | null>(null)
const paymentMethod = ref<number | null>(null)
const paymentReference = ref('')
const paymentMemo = ref('')
const paymentError = ref('')

const selectableAccounts = computed(() =>
  [...accounts.value].sort(
    (a, b) =>
      a.code.localeCompare(b.code, undefined, { numeric: true }) ||
      a.name.localeCompare(b.name) ||
      a.id - b.id,
  ),
)

const paymentAccounts = computed(() => {
  const currency = paymentFor.value?.currency_code || homeCurrency.value
  return (billOptions.value?.payment_accounts ?? []).filter((account) =>
    !account.currency_code || account.currency_code === homeCurrency.value || account.currency_code === currency,
  )
})

function accountOptionLabel(account: Pick<FormAccountOption, 'code' | 'name'>): string {
  return `${account.code} — ${account.name}`
}

function preferredAccountId(): number | null {
  const bank = paymentAccounts.value.find((account) => account.subtype === 'bank')
  return (bank ?? paymentAccounts.value[0])?.id ?? null
}

function describe(err: unknown): string {
  if (err instanceof DocumentsApiError) {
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
    case 'draft':
      return t('documentStatusDraft')
    case 'posted':
      return t('documentStatusPosted')
    case 'partial':
      return t('documentStatusPartial')
    case 'paid':
      return t('documentStatusPaid')
    case 'voided':
      return t('documentStatusVoided')
    default:
      return '—'
  }
}

function billQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(statusFilter.value ? { status: statusFilter.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

const searchOnInput = useLiveSearch(() => {
  if (!formMode.value && !detail.value) applyBillFilters()
})

function applyBillFilters(): void {
  listPage.value = 1
  void router.replace({ query: billQuery() })
  void refreshList()
}

function changeBillPage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: billQuery() })
  void refreshList()
}

function balanceOf(bill: BillSummary | null): number {
  if (!bill) return 0
  return bill.total_cents - bill.amount_paid_cents - (bill.reconciled_cents ?? 0)
}

function billTitle(bill: BillSummary): string {
  return bill.bill_no || bill.vendor_reference || `#${bill.id}`
}

async function loadVendors(): Promise<FormContactOption[]> {
  if (!props.contacts) return formContactOptions(slug.value, 'bills', route.params.id)
  const items: ContactRecord[] = []
  const seen = new Set<number>()
  let after: number | undefined
  for (let page = 0; page < 100; page += 1) {
    const result = await directory.listContacts(slug.value, {
      role: 'vendor',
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

async function refreshList(): Promise<void> {
  const page = await api.listBills(slug.value, {
    q: search.value.trim() || undefined,
    status: statusFilter.value || undefined,
    page: listPage.value,
    per_page: 25,
  })
  bills.value = page.items
  listMeta.value = page.meta ?? null
  homeCurrency.value = page.home_currency_code ?? ''
}

async function loadInitial(): Promise<void> {
  loading.value = true
  loadError.value = ''
  billRecord.value = null
  try {
    const [contactList, accountList, options] = await Promise.all([
      loadVendors(),
      (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'bills', route.params.id)),
      api.getBillOptions(slug.value),
    ])
    vendors.value = contactList
    accounts.value = accountList
    billOptions.value = options
    homeCurrency.value = options.company_currency_code
    if (detail.value || formMode.value) {
      const id = Number(route.params.id)
      const record =
        Number.isSafeInteger(id) && id > 0 ? await api.getBill(slug.value, id) : null
      if (!record && !formMode.value) {
        loadError.value = 'Bill not found.'
      }
      if (record) {
        billRecord.value = record
        if (formMode.value && mode.value === 'purchases-bills-edit') {
          populateForm(record)
        }
      }
      if (!record && mode.value === 'purchases-bills-create') {
        openCreate()
      }
    } else {
      const page = await api.listBills(slug.value, {
        q: search.value.trim() || undefined,
        status: statusFilter.value || undefined,
        page: listPage.value,
        per_page: 25,
      })
      bills.value = page.items
      listMeta.value = page.meta ?? null
      if (page.home_currency_code) homeCurrency.value = page.home_currency_code
    }
    await loadDimensionOptions()
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function loadDimensionOptions(): Promise<void> {
  const classes = await referenceLists.get<ClassificationRow>(slug.value, 'classifications')
  classOptions.value = classes.items.filter((row) => !props.taxCodesApi || row.is_active)
  const locations = await referenceLists.get<LocationRow>(slug.value, 'locations')
  locationOptions.value = locations.items.filter((row) => !props.taxCodesApi || row.is_active)
  const codes = await referenceLists.get<PurchaseTaxCode>(slug.value, 'tax-codes')
  taxCodeOptions.value = codes.items.filter(
    (row) =>
      !props.taxCodesApi || (row.is_active !== false &&
      (row.applies_to === undefined || row.applies_to === 'both' || row.applies_to === 'purchase_only')),
  )
  const items = await referenceLists.get<BillItemRow>(slug.value, 'items')
  itemOptions.value = items.items.filter((row) => !props.taxCodesApi || row.is_active !== false)
  const terms = await referenceLists.get<PaymentTermRow>(slug.value, 'payment-terms')
  termOptions.value = terms.items.filter((row) => !props.taxCodesApi || row.is_active)
}

function taxCodeLabel(code: PurchaseTaxCode): string {
  const name = code.code || code.name || `#${code.id}`
  return `${name} · ${code.rate}%`
}

const formTotals = computed(() => {
  let subtotal = 0
  let tax = 0
  let valid = true
  for (const line of formLines.value) {
    const amount = purchaseLineAmounts(line, taxCodeOptions.value)
    if (!amount.valid) {
      valid = false
      continue
    }
    subtotal += amount.subtotal
    tax += amount.primaryTax + amount.secondaryTax
  }
  return { subtotal, tax, total: subtotal + tax, valid }
})

function populateForm(bill: BillResult): void {
  editingBill.value = bill
  formVendor.value = bill.contact_id
  formNewVendor.value = ''

  formNumber.value = bill.bill_no ?? ''
  formReference.value = bill.vendor_reference ?? ''
  formDate.value = bill.bill_date
  formDueDate.value = bill.due_date
  formMemo.value = bill.memo ?? ''
  formTerms.value = bill.terms_id ?? null
  formLines.value = bill.lines.map((line) => {
    nextLineKey += 1
    return purchaseLineFromResult(line, nextLineKey)
  })
  if (!formLines.value.length) {
    formLines.value = [blankLine()]
  }
  formError.value = ''
  duplicateAck.value = false
  duplicateWarning.value = false
  pendingDuplicateAction.value = null
  errorText.value = ''
  statusText.value = ''
  formOpen.value = true
}

function openCreate(): void {
  editingBill.value = null
  formVendor.value = null
  formNewVendor.value = ''
  formNumber.value = ''
  formReference.value = ''
  formDate.value = todayDateString()
  formDueDate.value = addDays(todayDateString(), 30)
  formMemo.value = ''
  formTerms.value = null
  formLines.value = [blankLine()]
  formError.value = ''
  pendingAttachments.value = []
  duplicateAck.value = false
  duplicateWarning.value = false
  pendingDuplicateAction.value = null
  errorText.value = ''
  statusText.value = ''
  formOpen.value = true
}

function addDays(date: string, days: number): string {
  const parsed = new Date(`${date}T00:00:00Z`)
  parsed.setUTCDate(parsed.getUTCDate() + days)
  return parsed.toISOString().slice(0, 10)
}

function applyVendorDefaults(): void {
  const vendor = vendors.value.find((row) => row.id === formVendor.value)
  if (!vendor) {
    return
  }
  if (vendor.default_terms_id) {
    formTerms.value = vendor.default_terms_id
    const term = termOptions.value.find((row) => row.id === vendor.default_terms_id)
    if (term) {
      formDueDate.value = addDays(formDate.value, Number(term.days ?? 0))
    }
  }
  const defaultTax = purchaseDefaultTaxCodeId(vendor.default_tax_code_id, taxCodeOptions.value)
  if (defaultTax) {
    for (const line of formLines.value) {
      if (!line.tax_code_id) {
        line.tax_code_id = defaultTax
      }
    }
  }
}

function applyTerms(): void {
  if (!formTerms.value) {
    return
  }
  const term = termOptions.value.find((row) => row.id === formTerms.value)
  if (term) {
    formDueDate.value = addDays(formDate.value, Number(term.days ?? 0))
  }
}

function selectLineAccount(line: LineDraft): void {
  if (line.tax_code_id) return
  const account = accounts.value.find((row) => row.id === line.account_id)
  line.tax_code_id = purchaseDefaultTaxCodeId(account?.default_tax_code_id, taxCodeOptions.value)
  line.tax_overrides = prunePurchaseOverrides(line).tax_overrides
}

function applyItem(line: LineDraft): void {
  if (!line.item_id) {
    return
  }
  const item = itemOptions.value.find((row) => row.id === line.item_id)
  if (!item) {
    return
  }
  line.account_id = item.expense_account_id ?? item.income_account_id ?? line.account_id
  line.description = item.description?.trim() || item.name
  line.unit_price = centsToDecimalString(item.default_price_cents ?? 0)
  const [primary, secondary] = usableDefaultTaxPair(
    item.default_tax_code_id, item.default_secondary_tax_code_id, taxCodeOptions.value, 'purchase_only',
  )
  line.tax_code_id = primary
  line.secondary_tax_code_id = secondary
  line.tax_overrides = prunePurchaseOverrides(line).tax_overrides
}

function duplicateBill(): void {
  const source = billRecord.value
  if (!source) {
    return
  }
  openCreate()
  formVendor.value = source.contact_id
  formTerms.value = source.terms_id ?? null
  formMemo.value = source.memo ?? ''
  formLines.value = source.lines.map((line) => {
    nextLineKey += 1
    return purchaseLineFromResult(line, nextLineKey)
  })
  if (!formLines.value.length) {
    formLines.value = [blankLine()]
  }
  if (formTerms.value) {
    applyTerms()
  }
}

async function uploadPendingAttachments(billId: number): Promise<void> {
  if (!pendingAttachments.value.length) {
    return
  }
  await attachmentsApi.upload(slug.value, 'bill', billId, pendingAttachments.value, () => {})
  pendingAttachments.value = []
}

function choosePendingAttachments(event: Event): void {
  const input = event.target as HTMLInputElement
  pendingAttachments.value = Array.from(input.files ?? [])
}

function closeForm(): void {
  formOpen.value = false
  formError.value = ''
  editingBill.value = null
  if (formMode.value) {
    void router.push({ name: 'purchases-bills', params: { company: slug.value } })
  }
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

function buildPayload(): BillWritePayload | null {
  formError.value = ''
  const built = buildBillPayload({
    contact_id: formVendor.value,
    new_contact_name: formNewVendor.value,
    bill_no: formNumber.value,
    vendor_reference: formReference.value,
    bill_date: formDate.value,
    due_date: formDueDate.value,
    terms_id: formTerms.value,
    memo: formMemo.value,
    lines: formLines.value,
  })
  if (!built.ok) {
    formError.value = purchaseError(built.error)
    return null
  }
  return built.payload
}

function purchaseError(error: string): string {
  switch (error) {
    case 'vendor':
      return t('billsRequiredVendor')
    case 'date':
      return t('billsRequiredDate')
    case 'account':
      return t('billsRequiredAccount')
    case 'unit_price':
      return t('billsInvalidAmount')
    case 'quantity':
      return t('billsInvalidQuantity')
    case 'discount':
      return t('billsInvalidDiscount')
    case 'tax':
      return t('billsDuplicateTax')
    case 'override':
      return t('billsInvalidTaxOverride')
    default:
      return t('billsRequiredLines')
  }
}

async function duplicateBillNoExists(): Promise<boolean> {
  if (duplicateAck.value || billOptions.value?.warn_duplicate_bill_no === false) {
    return false
  }
  const reference = formReference.value.trim()
  if (!reference || !formVendor.value) {
    return false
  }
  try {
    return await api.billReferenceExists(slug.value, formVendor.value, reference, editingBill.value?.id)
  } catch {
    // The warning is advice; a failed check does not stop the save.
    return false
  }
}

async function requestDuplicateConfirmation(action: 'draft' | 'post'): Promise<boolean> {
  if (!(await duplicateBillNoExists())) {
    return false
  }
  pendingDuplicateAction.value = action
  duplicateWarning.value = true
  return true
}

function confirmDuplicateBillNo(): void {
  const action = pendingDuplicateAction.value
  duplicateWarning.value = false
  pendingDuplicateAction.value = null
  duplicateAck.value = true
  if (action === 'post') {
    void postBillForm()
  } else {
    void saveDraft()
  }
}

async function saveDraft(): Promise<void> {
  if (loading.value || loadError.value) return
  const payload = buildPayload()
  if (!payload) {
    return
  }
  if (await requestDuplicateConfirmation('draft')) {
    return
  }
  await perform(async () => {
    if (editingBill.value) {
      const current = editingBill.value
      await withLease(slug.value, 'bills', current.record_id, async () => {
        const result = await api.updateBill(
          slug.value,
          current.id,
          payload,
          lock.credentials.value,
        )
        statusText.value = t('billsUpdated', { no: billTitle(result) })
        closeForm()
      })
      return
    }
    const result = await api.createBill(slug.value, payload)
    await uploadPendingAttachments(result.id)
    statusText.value = t('billsCreated', { no: billTitle(result) })
    closeForm()
  })
}

async function postBillForm(): Promise<void> {
  if (loading.value || loadError.value) return
  const payload = buildPayload()
  if (!payload) {
    return
  }
  if (await requestDuplicateConfirmation('post')) {
    return
  }
  await perform(async () => {
    let saved: BillResult
    if (editingBill.value) {
      const current = editingBill.value
      let updated: BillResult | null = null
      await withLease(slug.value, 'bills', current.record_id, async () => {
        updated = await api.updateBill(
          slug.value,
          current.id,
          payload,
          lock.credentials.value,
        )
      })
      saved = updated as unknown as BillResult
    } else {
      saved = await api.createBill(slug.value, payload)
      await uploadPendingAttachments(saved.id)
    }
    const posted = await api.runBillAction(slug.value, saved.id, 'post', lock.credentials.value)
    statusText.value = t('billsPosted', { no: billTitle(posted) })
    closeForm()
  })
}

async function postBill(bill: BillSummary | null): Promise<void> {
  if (!bill) return
  await withLease(slug.value, 'bills', bill.record_id, async () => {
    await perform(async () => {
      const result = await api.runBillAction(slug.value, bill.id, 'post', lock.credentials.value)
      statusText.value = t('billsPosted', { no: billTitle(result) })
      pendingVoid.value = null
      if (detail.value) {
        billRecord.value = result
      } else {
        await refreshList()
      }
    })
  })
}

function requestVoid(bill: BillSummary | null): void {
  if (!bill) return
  errorText.value = ''
  pendingVoid.value = bill
}

async function confirmVoid(): Promise<void> {
  const bill = pendingVoid.value
  if (!bill) {
    return
  }
  await withLease(slug.value, 'bills', bill.record_id, async () => {
    await perform(async () => {
      const result = await api.runBillAction(slug.value, bill.id, 'void', lock.credentials.value)
      statusText.value = t('billsVoided', { no: billTitle(result) })
      pendingVoid.value = null
      if (detail.value) {
        await router.push({ name: 'purchases-bills', params: { company: slug.value } })
      } else {
        await refreshList()
      }
    })
  })
}

function openPayment(bill: BillSummary | null): void {
  if (!bill) return
  pendingVoid.value = null
  errorText.value = ''
  statusText.value = ''
  paymentError.value = ''
  paymentFor.value = bill
  paymentVendor.value = bill.contact_id ?? null
  paymentDate.value = todayDateString()
  paymentAmount.value = centsToDecimalString(balanceOf(bill))
  paymentAccount.value = preferredAccountId()
  paymentMethod.value = null
  paymentReference.value = ''
  paymentMemo.value = ''
}

function applyPaymentVendorDefaults(): void {
  const vendor = vendors.value.find((row) => row.id === paymentVendor.value)
  if (paymentMemo.value === '' && vendor?.account_no) {
    paymentMemo.value = vendor.account_no
  }
}

function closePayment(): void {
  paymentFor.value = null
  paymentError.value = ''
}

async function submitPayment(): Promise<void> {
  const bill = paymentFor.value
  if (!bill) {
    return
  }
  paymentError.value = ''
  if (!paymentVendor.value) {
    paymentError.value = t('paymentRequiredVendor')
    return
  }
  if (!paymentAccount.value) {
    paymentError.value = t('paymentRequiredAccount')
    return
  }
  const amount = parseDecimalToCents(paymentAmount.value)
  const balance = balanceOf(bill)
  if (amount === null || amount <= 0 || amount > balance) {
    paymentError.value = t('paymentInvalidAmount')
    return
  }
  await perform(async () => {
    const currency = bill.currency_code || homeCurrency.value
    const created = await api.createBillPayment(slug.value, {
      contact_id: paymentVendor.value as number,
      payment_date: paymentDate.value.trim(),
      paid_from_account_id: paymentAccount.value as number,
      ...(paymentMethod.value ? { payment_method_id: paymentMethod.value } : {}),
      ...(paymentReference.value.trim() ? { reference: paymentReference.value.trim() } : {}),
      amount_cents: amount,
      ...(currency ? { currency_code: currency } : {}),
      ...(paymentMemo.value.trim() ? { memo: paymentMemo.value.trim() } : {}),
      applications: [{ bill_id: bill.id, amount_cents: amount }],
    })
    await api.runBillPaymentAction(slug.value, created.id, 'post')
    lastPayment.value = { company: slug.value, id: created.id }
    statusText.value = t('paymentRecorded', { no: billTitle(bill) })
    closePayment()
    await refreshList()
  })
}

async function reconcile(id: number): Promise<void> {
  await perform(async () => {
    const result = await api.reconcileSettled(slug.value, 'bills', id)
    statusText.value = result.cents > 0
      ? `Closed ${formatCents(result.cents)} in settled balance.`
      : 'No ledger-settled balance to close.'
    if (detail.value) {
      billRecord.value = await api.getBill(slug.value, id)
    } else {
      await refreshList()
    }
  })
}

watch(
  () => route.fullPath,
  () => {
    void loadInitial()
  },
)

onMounted(loadInitial)
</script>

<template>
  <AppShell>
    <RouterLink v-if="formMode || detail" :to="`/${slug}/purchases/bills`" class="mb-3 inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground">
      <UiIcon name="arrow-left" /> {{ t('billsTitle') }}
    </RouterLink>
    <div class="mb-5 flex flex-wrap items-start justify-between gap-3">
      <div>

        <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ formMode ? (mode === 'purchases-bills-edit' ? 'Edit bill' : t('billsNew')) : detail ? 'Bill ' : t('billsTitle') }}<span v-if="detail && !formMode" class="whitespace-nowrap">{{ billRecord?.bill_no }}</span></h1>
        <p v-if="!formMode && !detail" class="mt-1 text-sm text-muted-foreground">{{ t('billsIntro') }}</p>
      </div>
      <button
        v-if="!formMode && !detail"
        type="button"
        data-testid="new-bill"
        class="ui-button ui-button-primary"
        :disabled="busy"
        @click="router.push({ name: 'purchases-bills-create', params: { company: slug } })"
      >
        <UiIcon name="plus" />
        {{ t('billsNew') }}
      </button>
      <div v-if="detail && billRecord && !formMode" class="flex flex-wrap items-center gap-2">
        <button
          v-if="billRecord.status === 'posted' || billRecord.status === 'partial'"
          type="button"
          class="ui-button ui-button-primary"
          :disabled="busy"
          @click="openPayment(billRecord)"
        >{{ t('billsPay') }}</button>
        <UiRowActions label="Bill actions" caption="Actions" data-testid="bill-detail-actions" v-slot="{ close }">
          <DocumentPrintButton :company="slug" :path="`bills/${billRecord.id}/print`" />
          <RouterLink
            v-if="billRecord.status !== 'voided'"
            class="ui-menu-item"
            data-testid="edit-bill"
            :to="{ name: 'purchases-bills-edit', params: { company: slug, id: billRecord.id } }"
            @click="close"
          >{{ t('billsEdit') }}</RouterLink>
          <button
            v-if="billRecord.status !== 'voided'"
            type="button"
            class="ui-menu-item"
            :disabled="busy"
            data-testid="duplicate-bill"
            @click="close(); duplicateBill()"
          >{{ t('billsDuplicate') }}</button>
          <button
            v-if="billRecord.status === 'draft'"
            type="button"
            class="ui-menu-item"
            :disabled="busy"
            data-testid="post-bill-detail"
            @click="close(); postBill(billRecord)"
          >{{ t('billsPost') }}</button>
          <template v-if="billRecord.status === 'posted' || billRecord.status === 'partial'">
            <button
              v-if="billRecord.bill_type !== 'employee_reimbursement'"
              type="button"
              class="ui-menu-item"
              :disabled="busy"
              data-testid="reconcile-bill-detail"
              @click="close(); reconcile(billRecord.id)"
            >Close settled balance</button>
            <button type="button" class="ui-menu-item text-destructive" :disabled="busy" data-testid="void-bill-detail" @click="close(); requestVoid(billRecord)">
              {{ t('billsVoid') }}
            </button>
          </template>
        </UiRowActions>
      </div>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <DocumentPrintButton v-if="lastPayment?.company === slug" :company="slug" :path="`bill-payments/${lastPayment.id}/print`" label="Print payment" />
    </div>

    <form
      v-if="formOpen"
      class="mt-4"
      data-testid="bill-form"
      @submit.prevent="postBillForm"
    >
      <UiModal :open="duplicateWarning" :label="'Possible duplicate bill'" class="max-w-lg" @close="duplicateWarning = false">
        <div
          v-if="duplicateWarning"
          class="p-5"
          data-testid="bill-duplicate-warning"
        >
          <p class="text-sm font-medium">
            {{ t('billsDuplicateWarning', { reference: formReference.trim() }) }}
          </p>
          <div class="mt-3 flex gap-2">
            <button
              type="button"
              data-testid="bill-duplicate-save"
              class="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground"
              @click="confirmDuplicateBillNo"
            >
              {{ t('billsDuplicateSaveAnyway') }}
            </button>
            <button
              type="button"
              class="rounded-md border border-border px-3 py-2 text-sm"
              @click="duplicateWarning = false"
            >
              {{ t('billsCancel') }}
            </button>
          </div>
        </div>
      </UiModal>
      <Notice v-if="formError" kind="error" :message="formError" class="mt-3" />
      <div class="mt-4 grid gap-4 md:grid-cols-2">
        <div>
          <label class="text-sm font-medium" for="bill-vendor">{{ t('billsVendor') }}</label>
          <UiContactCombo
            id="bill-vendor"
            v-model="formVendor"
            data-testid="bill-vendor"
            class="mt-1"
            @update:model-value="applyVendorDefaults"
            :placeholder="t('billsVendorPlaceholder')"
            clearable
            :options="vendors.map((option) => ({ value: option.id, label: option.display_name }))"
            allow-create
            @create="formNewVendor = $event"
          />
          <NewContactField
            v-model="formNewVendor" :selected="formVendor"
            :label="t('newVendorName')"
            testid="bill-new-vendor"
            :placeholder="t('newVendorPlaceholder')"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="bill-number">{{ t('billsNumber') }}</label>
          <input
            id="bill-number"
            v-model="formNumber"
            data-testid="bill-number"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
            :placeholder="t('billsNumberHint')"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="bill-reference">{{ t('billsVendorReference') }}</label>
          <input
            id="bill-reference"
            v-model="formReference"
            data-testid="bill-reference"
            placeholder="Their invoice #"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="bill-terms">{{ t('billsTerms') }}</label>
          <select
            id="bill-terms"
            v-model.number="formTerms"
            data-testid="bill-terms"
            class="mt-1 ui-field px-3 py-2"
            @change="applyTerms"
          >
            <option :value="null">{{ t('billsTermsNone') }}</option>
            <option v-for="term in termOptions" :key="term.id" :value="term.id">{{ term.name }}</option>
          </select>
        </div>
        <div>
          <label class="text-sm font-medium" for="bill-date">{{ t('billsDate') }}</label>
          <input
            id="bill-date"
            v-model="formDate"
            data-testid="bill-date"
            class="mt-1 ui-field px-3 py-2"
            type="date"
          />
        </div>
        <div>
          <label class="text-sm font-medium" for="bill-due">{{ t('billsDueDate') }}</label>
          <input
            id="bill-due"
            v-model="formDueDate"
            data-testid="bill-due"
            class="mt-1 ui-field px-3 py-2"
            type="date"
          />
        </div>
        <div class="md:col-span-2">
          <label class="text-sm font-medium" for="bill-memo">{{ t('billsMemo') }}</label>
          <input
            id="bill-memo"
            v-model="formMemo"
            data-testid="bill-memo"
            class="mt-1 ui-field px-3 py-2"
            type="text"
            autocomplete="off"
          />
        </div>
      </div>

      <div class="ui-card mt-6">
        <table class="ui-table table-fixed text-sm [&_:is(th,td)]:px-2" @keydown.tab="tabToAddLine($event, addLine)">
          <caption class="sr-only">{{ t('documentLinesHeading') }}</caption>
          <thead class="hidden bg-muted lg:table-header-group">
            <tr>
              <th class="w-[11%]" scope="col">Item</th>
              <th scope="col">{{ t('documentLineDescription') }}</th>
              <th class="w-[12%]" scope="col">{{ t('documentLineAccount') }}</th>
              <th class="w-14 whitespace-nowrap text-right" scope="col">Qty</th>
              <th class="w-24 whitespace-nowrap text-right" scope="col">Unit cost</th>
              <th class="w-14 whitespace-nowrap text-right" scope="col">Disc %</th>
              <th class="w-[12%]" scope="col">{{ t('documentLineTax') }}</th>
              <th v-if="companyFeatures.enabled('features_classes')" class="w-[7.5%]" scope="col">{{ t('documentLineClass') }}</th>
              <th v-if="companyFeatures.enabled('features_locations')" class="w-[7.5%]" scope="col">{{ t('documentLineLocation') }}</th>
              <th class="w-22 whitespace-nowrap text-right" scope="col">{{ t('documentTotal') }}</th>
              <th class="w-10" scope="col"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <template v-for="(line, index) in formLines" :key="line.key">
              <tr data-line-editor-row class="block border-b border-border p-2 align-top lg:table-row lg:border-0 lg:p-0" data-testid="bill-line">
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">Item</span>
                  <UiItemCombo
                      v-model="line.item_id"
                      data-testid="bill-line-item"
                      :aria-label="t('documentLineItem')"
                      @update:model-value="applyItem(line)"
                      :placeholder="t('documentLineItemPlaceholder')"
                      clearable
                      :options="itemOptions.map((option) => ({ value: option.id, label: option.name, sublabel: option.sku }))"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineDescription') }}</span>
                  <input
                      v-model="line.description"
                      data-testid="bill-line-description"
                      class="ui-field px-2 py-2 text-sm"
                      type="text"
                      :aria-label="t('documentLineDescription')"
                      :placeholder="t('documentLineDescription')"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineAccount') }}</span>
                  <UiAccountCombo
                      v-model="line.account_id"
                      data-testid="bill-line-account"
                      @update:model-value="selectLineAccount(line)"
                      :aria-label="t('documentLineAccount')"
                      :placeholder="t('documentLineAccountPlaceholder')"
                      clearable
                      :options="selectableAccounts.map((option) => ({ value: option.id, label: accountOptionLabel(option) }))"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineQuantity') }}</span>
                  <input
                      v-model="line.quantity"
                      data-testid="bill-line-quantity"
                      class="ui-field px-2 py-2 text-right font-mono text-sm"
                      type="text"
                      inputmode="decimal"
                      :aria-label="t('documentLineQuantity')"
                      :placeholder="t('documentLineQuantity')"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineUnitPrice') }}</span>
                  <input
                      v-model="line.unit_price"
                      data-testid="bill-line-unit-price"
                      class="ui-field px-2 py-2 text-right font-mono text-sm"
                      type="text"
                      inputmode="decimal"
                      :aria-label="t('documentLineUnitPrice')"
                      :placeholder="t('documentLineUnitPrice')"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">Disc %</span>
                  <input
                      v-model="line.discount_pct"
                      data-testid="bill-line-discount-pct"
                      class="ui-field px-2 py-2 text-right font-mono text-sm"
                      type="text"
                      inputmode="decimal"
                      :aria-label="t('documentLineDiscountPct')"
                      placeholder="0"
                    />
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineTax') }}</span>
                  <div class="space-y-1">
                    <UiTaxCombo
                        v-model="line.tax_code_id"
                        data-testid="bill-line-tax-code"
                        @update:model-value="line.tax_overrides = prunePurchaseOverrides(line).tax_overrides"
                        :aria-label="t('documentLineTax')"
                      :placeholder="t('documentLineTaxPlaceholder')"
                        clearable
                        :options="taxCodeOptions.map((option) => ({ value: option.id, label: taxCodeLabel(option) }))"
                      />
                    <div v-if="line.tax_code_id" class="mt-1">
                      <input
                        :aria-label="t('billsTaxOverride')"
                          v-model="line.tax_overrides[String(line.tax_code_id)]"
                          data-testid="bill-line-tax-override"
                          class="ui-field px-2 py-2 text-right font-mono text-sm"
                          type="text"
                          inputmode="decimal"
                          :placeholder="t('billsTaxOverridePlaceholder')"
                        />
                    </div>
                    <UiTaxCombo
                        v-model="line.secondary_tax_code_id"
                        data-testid="bill-line-secondary-tax-code"
                        @update:model-value="line.tax_overrides = prunePurchaseOverrides(line).tax_overrides"
                        :aria-label="t('documentLineSecondTax')"
                      :placeholder="t('documentLineSecondTax')"
                        clearable
                        :options="taxCodeOptions.map((option) => ({ value: option.id, label: taxCodeLabel(option) }))"
                      />
                    <div v-if="line.secondary_tax_code_id" class="mt-1">
                      <input
                        :aria-label="t('billsTaxOverride')"
                          v-model="line.tax_overrides[String(line.secondary_tax_code_id)]"
                          data-testid="bill-line-secondary-tax-override"
                          class="ui-field px-2 py-2 text-right font-mono text-sm"
                          type="text"
                          inputmode="decimal"
                          :placeholder="t('billsTaxOverridePlaceholder')"
                        />
                    </div>
                  </div>
                </td>
                <td v-if="companyFeatures.enabled('features_classes')" class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineClass') }}</span>
                  <select
                      v-if="companyFeatures.enabled('features_classes')"
                      v-model.number="line.class_id"
                      data-testid="bill-line-class"
                      class="ui-field px-2 py-2 text-sm"
                      :aria-label="t('documentLineClass')"
                    >
                      <option :value="null">{{ t('documentLineClass') }}: {{ t('documentLineNone') }}</option>
                      <option v-for="option in classOptions" :key="option.id" :value="option.id">
                        {{ option.name }}
                      </option>
                    </select>
                </td>
                <td v-if="companyFeatures.enabled('features_locations')" class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentLineLocation') }}</span>
                  <select
                      v-if="companyFeatures.enabled('features_locations')"
                      v-model.number="line.location_id"
                      data-testid="bill-line-location"
                      class="ui-field px-2 py-2 text-sm"
                      :aria-label="t('documentLineLocation')"
                    >
                      <option :value="null">{{ t('documentLineLocation') }}: {{ t('documentLineNone') }}</option>
                      <option v-for="option in locationOptions" :key="option.id" :value="option.id">
                        {{ option.name }}
                      </option>
                    </select>
                </td>
                <td class="block lg:table-cell">
                  <span class="mb-1 block text-xs font-medium text-muted-foreground lg:hidden">{{ t('documentTotal') }}</span>
                  <span class="block text-right font-mono tabular-nums whitespace-nowrap">{{ formatCents(purchaseLineAmounts(line, taxCodeOptions).total) }}</span>
                </td>
                <td class="block lg:table-cell">
                  <button
                    type="button"
                    class="ui-button ui-button-ghost ui-button-icon"
                    data-testid="remove-bill-line"
                    :aria-label="t('documentRemoveLine')"
                    :disabled="formLines.length <= 1"
                    @click="removeLine(index)"
                  ><UiIcon name="trash" /></button>
                </td>
              </tr>
            </template>
          </tbody>
          <PurchaseTotals
            :columns-before-total="7 + Number(companyFeatures.enabled('features_classes')) + Number(companyFeatures.enabled('features_locations'))"
            v-bind="formTotals"
            test-id-prefix="bill"
          />
        </table>
      </div>

      <button
        type="button"
        data-testid="add-bill-line"
        class="mt-3 ui-button ui-button-ghost"
        @click="addLine"
      >
        <UiIcon name="plus" /> {{ t('documentAddLine') }}
      </button>

      <AttachmentsPanel
        v-if="editingBill"
        :slug="slug"
        document-type="bill"
        :document-id="editingBill.id"
        class="mt-5"
      />
      <div v-else class="mt-5 rounded-lg border border-border p-4">
        <label class="text-sm font-medium" for="bill-new-attachments">{{ t('billsAttachments') }}</label>
        <input
          id="bill-new-attachments"
          type="file"
          multiple
          accept=".pdf,image/*,.doc,.docx,.xls,.xlsx"
          data-testid="bill-new-attachments"
          class="mt-2 block w-full text-sm"
          @change="choosePendingAttachments"
        />
        <p v-if="pendingAttachments.length" class="mt-2 text-sm text-muted-foreground">
          {{ t('billsAttachmentsQueued', { count: pendingAttachments.length }) }}
        </p>
      </div>

      <div class="mt-5 flex flex-wrap gap-2">
        <button
          v-if="editingBill?.journal_entry_id"
          type="submit"
          data-testid="save-bill"
          class="ui-button ui-button-primary"
          :disabled="busy"
        >
          {{ t('billsSaveChanges') }}
        </button>
        <template v-else>
          <button
            type="button"
            data-testid="save-bill-draft"
            class="inline-flex h-10 items-center justify-center rounded-md border border-border bg-card px-4 text-sm font-medium disabled:opacity-60"
            :disabled="busy"
            @click="saveDraft"
          >
            {{ t('billsSaveDraft') }}
          </button>
          <button
            type="submit"
            data-testid="post-bill-form"
            class="ui-button ui-button-primary"
            :disabled="busy"
          >
            {{ t('billsPost') }}
          </button>
        </template>
        <button
          type="button"
          data-testid="cancel-bill"
          class="ui-button ui-button-outline"
          @click="closeForm"
        >
          {{ t('billsCancel') }}
        </button>
      </div>
    </form>

    <UiModal :open="!!pendingVoid" :label="'Void bill'" class="max-w-lg" @close="pendingVoid = null">
      <div v-if="pendingVoid" class="p-5" data-testid="bill-void-confirm">
        <p class="text-sm font-medium">
          {{ t('billsConfirmVoid', { no: billTitle(pendingVoid) }) }}
        </p>
        <div class="mt-3 flex flex-wrap gap-2">
          <button
            type="button"
            data-testid="bill-void-yes"
            class="inline-flex h-10 items-center justify-center rounded-md bg-destructive px-4 text-sm font-medium text-primary-foreground disabled:opacity-60"
            :disabled="busy"
            @click="confirmVoid"
          >
            {{ t('billsVoid') }}
          </button>
          <button
            type="button"
            data-testid="bill-void-no"
            class="ui-button ui-button-outline"
            @click="pendingVoid = null"
          >
            {{ t('billsCancel') }}
          </button>
        </div>
      </div>
    </UiModal>

    <UiModal :open="!!paymentFor" :label="'Pay bill'" class="max-w-3xl" @close="closePayment">
      <form
        v-if="paymentFor"
        class="p-5"
        data-testid="payment-form"
        @submit.prevent="submitPayment"
      >
        <h2 class="text-lg font-semibold">
          {{ t('paymentHeading', { no: billTitle(paymentFor) }) }}
        </h2>
        <p class="mt-1 text-sm text-muted-foreground">
          {{ t('documentTotal') }}: <span class="font-mono tabular-nums">{{ formatCents(paymentFor.total_cents) }}</span>
          · {{ t('billsColBalance') }}:
          <span class="font-mono tabular-nums">{{ formatCents(balanceOf(paymentFor)) }} {{ paymentFor.currency_code || homeCurrency }}</span>
        </p>
        <Notice v-if="paymentError || errorText" kind="error" :message="paymentError || errorText" class="mt-3" />
        <div class="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <div>
            <label class="text-sm font-medium" for="payment-vendor">{{ t('paymentVendor') }}</label>
            <UiCombo
              id="payment-vendor"
              v-model="paymentVendor"
              data-testid="payment-vendor"
              class="mt-1"
              @update:model-value="applyPaymentVendorDefaults"
              :aria-label="t('paymentVendor')"
              :placeholder="t('billsVendorPlaceholder')"
              clearable
              :options="vendors.map((option) => ({ value: option.id, label: option.display_name }))"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="payment-date">{{ t('paymentDate') }}</label>
            <input
              id="payment-date"
              v-model="paymentDate"
              data-testid="payment-date"
              class="mt-1 ui-field px-3 py-2"
              type="date"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="payment-amount">{{ t('paymentAmount') }}</label>
            <input
              id="payment-amount"
              v-model="paymentAmount"
              data-testid="payment-amount"
              class="mt-1 ui-field px-3 py-2 text-right font-mono"
              type="text"
              inputmode="decimal"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="payment-account">{{ t('paymentAccount') }}</label>
            <UiCombo
              id="payment-account"
              v-model="paymentAccount"
              data-testid="payment-account"
              class="mt-1"
              :aria-label="t('paymentAccount')"
              :placeholder="t('paymentAccountPlaceholder')"
              clearable
              :options="paymentAccounts.map((option) => ({ value: option.id, label: accountOptionLabel(option) }))"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="payment-method">{{ t('paymentMethod') }}</label>
            <select
              id="payment-method"
              v-model.number="paymentMethod"
              data-testid="payment-method"
              class="mt-1 ui-field px-3 py-2"
            >
              <option :value="null">{{ t('paymentMethodPlaceholder') }}</option>
              <option v-for="method in billOptions?.payment_methods ?? []" :key="method.id" :value="method.id">
                {{ method.name }}
              </option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="payment-reference">{{ t('paymentReference') }}</label>
            <input
              id="payment-reference"
              v-model="paymentReference"
              data-testid="payment-reference"
              class="mt-1 ui-field px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="payment-memo">{{ t('paymentMemo') }}</label>
            <input
              id="payment-memo"
              v-model="paymentMemo"
              data-testid="payment-memo"
              class="mt-1 ui-field px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
        </div>
        <div class="mt-5 flex flex-wrap gap-2">
          <button
            type="submit"
            data-testid="save-payment"
            class="ui-button ui-button-primary"
            :disabled="busy"
          >
            {{ t('paymentSave') }}
          </button>
          <button
            type="button"
            data-testid="cancel-payment"
            class="ui-button ui-button-outline"
            @click="closePayment"
          >
            {{ t('paymentCancel') }}
          </button>
        </div>
      </form>
    </UiModal>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('billsLoading') }}</p>

    <section v-else-if="detail && billRecord && !formMode" class="mt-6 space-y-4">
      <dl class="grid grid-cols-2 gap-3 rounded-lg border border-border p-4 text-sm sm:grid-cols-4">
        <div><dt class="text-muted-foreground">Vendor</dt><dd>{{ vendors.find((v) => v.id === billRecord?.contact_id)?.display_name || billRecord.contact_id }}</dd></div>
        <div><dt class="text-muted-foreground">Date</dt><dd>{{ billRecord.bill_date }}</dd></div>
        <div><dt class="text-muted-foreground">Due</dt><dd>{{ billRecord.due_date }}</dd></div>
        <div><dt class="text-muted-foreground">Status</dt><dd><UiBadge :tone="billStatusTone(billRecord.status)">{{ statusLabel(billRecord.status) }}</UiBadge></dd></div>
      </dl>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted"><tr>
            <th class="p-3">Description</th><th class="p-3">Account</th>
            <th class="p-3 text-right">Qty</th><th class="p-3 text-right">Unit</th>
            <th class="p-3 text-right">Tax</th><th class="p-3 text-right">Total</th>
          </tr></thead>
          <tbody>
            <tr v-for="line in billRecord.lines" :key="line.id" class="border-t border-border">
              <td class="p-3">{{ line.description }} <RouterLink v-if="accounts.some((account) => account.id === line.account_id && account.subtype === 'fixed_asset')" :to="{ name: 'accounting-assets-create', params: { company: slug }, query: { source_type: 'bill_line', source_id: line.id } }" class="ml-2 text-primary underline">Create asset record</RouterLink></td>
              <td class="p-3">{{ accounts.find((a) => a.id === line.account_id)?.name || line.account_id }}</td>
              <td class="p-3 text-right">{{ line.quantity }}</td>
              <td class="p-3 text-right tabular-nums whitespace-nowrap">{{ formatCents(line.unit_price_cents) }}</td>
              <td class="p-3 text-right tabular-nums whitespace-nowrap">{{ formatCents(line.line_tax_cents + (line.secondary_tax_cents ?? 0)) }}</td>
              <td class="p-3 text-right tabular-nums whitespace-nowrap">{{ formatCents(line.line_total_cents) }} {{ billRecord.currency_code }}</td>
            </tr>
          </tbody>
          <tfoot class="bg-muted">
            <tr><th scope="row" colspan="5" class="text-right">Subtotal</th><td class="text-right font-mono whitespace-nowrap">{{ formatCents(billRecord.subtotal_cents) }}</td></tr>
            <tr><th scope="row" colspan="5" class="text-right">Tax</th><td class="text-right font-mono whitespace-nowrap">{{ formatCents(billRecord.tax_cents) }}</td></tr>
            <tr><th scope="row" colspan="5" class="text-right">Total</th><td class="text-right font-mono font-semibold whitespace-nowrap">{{ formatCents(billRecord.total_cents) }} {{ billRecord.currency_code }}</td></tr>
            <tr><th scope="row" colspan="5" class="text-right">Paid</th><td class="text-right font-mono whitespace-nowrap">{{ formatCents(billRecord.amount_paid_cents) }}</td></tr>
            <tr><th scope="row" colspan="5" class="text-right">Balance due</th><td class="text-right font-mono font-semibold whitespace-nowrap">{{ formatCents(balanceOf(billRecord)) }}</td></tr>
          </tfoot>
        </table>
      </div>
      <section v-if="billRecord.applied_payments?.length" aria-label="Payments applied" data-testid="bill-payment-applications">
        <h2 class="mb-2 font-semibold">Payments applied</h2>
        <div class="ui-card overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted">
              <tr><th scope="col">Payment #</th><th scope="col">Date</th><th scope="col" class="text-right">Applied</th></tr>
            </thead>
            <tbody>
              <tr v-for="(payment, index) in billRecord.applied_payments" :key="index" data-testid="bill-payment-application-row">
                <td class="whitespace-nowrap font-mono"><RouterLink :to="`/${slug}/purchases/bill-payments/${payment.payment_id}`" class="underline">{{ payment.payment_no }}</RouterLink></td>
                <td class="whitespace-nowrap">{{ payment.payment_date }}</td>
                <td class="whitespace-nowrap text-right font-mono tabular-nums">{{ formatCents(payment.amount_cents) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
      <p v-if="billRecord.memo" class="whitespace-pre-wrap text-sm text-muted-foreground">{{ billRecord.memo }}</p>
      <AttachmentsPanel :slug="slug" document-type="bill" :document-id="billRecord.id" />
    </section>

    <template v-else-if="!formMode">
      <form class="mt-6 flex flex-col gap-2 sm:flex-row" @submit.prevent="applyBillFilters">
        <input v-model="search" type="search" data-testid="bill-search" @input="searchOnInput" :placeholder="t('billsSearchPlaceholder')" class="w-full max-w-md rounded-md border border-border bg-card px-3 py-2 text-sm" />
        <select v-model="statusFilter" data-testid="bill-status-filter" class="rounded-md border border-border bg-card px-3 py-2 text-sm" @change="applyBillFilters">
          <option value="">{{ t('billsAllStatuses') }}</option>
          <option value="draft">{{ t('documentStatusDraft') }}</option>
          <option value="posted">{{ t('documentStatusPosted') }}</option>
          <option value="partial">{{ t('documentStatusPartial') }}</option>
          <option value="paid">{{ t('documentStatusPaid') }}</option>
          <option value="void">{{ t('documentStatusVoid') }}</option>
        </select>
        <button type="submit" class="ui-button ui-button-outline"><UiIcon name="magnifying-glass" /> Search</button>
      </form>

      <p
        v-if="!bills.length"
        class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
      >
        {{ t('billsEmpty') }}
      </p>

      <div v-else class="mt-4 space-y-3 lg:hidden">
        <UiDocumentListCard
          v-for="bill in bills"
          :key="bill.id"
          :to="{ name: 'purchases-bills-show', params: { company: slug, id: bill.id } }"
          :number="bill.bill_no"
          :name="bill.contact_name"
          :date="bill.bill_date"
          :date-note="`Due ${bill.due_date}`"
          :total="`${formatCents(bill.total_cents)} ${bill.currency_code}`"
          :total-note="`Bal ${formatCents(balanceOf(bill))}`"
        >
          <UiBadge :tone="billStatusTone(bill.status)">{{ statusLabel(bill.status) }}</UiBadge>
        </UiDocumentListCard>
      </div>
      <div v-if="bills.length" class="ui-card mt-4 hidden lg:block">
        <table class="ui-table" data-testid="bill-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2 font-medium">{{ t('billsColDate') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('billsColNumber') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('billsVendor') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('billsColVendorRef') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('billsColDueDate') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('billsColTotal') }}</th>
              <th class="px-3 py-2 text-right font-medium">{{ t('billsColBalance') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('billsColStatus') }}</th>
              <th class="w-10"><span class="sr-only">{{ t('billsColActions') }}</span></th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="bill in bills"
              :key="bill.id"
              class="border-t border-border align-top"
              :data-testid="`bill-row-${bill.id}`"
            >
              <td class="px-3 py-2 whitespace-nowrap">{{ bill.bill_date }}</td>
              <td class="px-3 py-2 font-medium">
                <RouterLink class="whitespace-nowrap text-primary hover:underline" :to="{ name: 'purchases-bills-show', params: { company: slug, id: bill.id } }">
                  {{ bill.bill_no }}
                </RouterLink>
              </td>
              <td class="px-3 py-2">{{ bill.contact_name }}</td>
              <td class="px-3 py-2">{{ bill.vendor_reference }}</td>
              <td class="px-3 py-2 whitespace-nowrap">{{ bill.due_date }}</td>
              <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                {{ formatCents(bill.total_cents) }} {{ bill.currency_code }}
              </td>
              <td class="px-3 py-2 text-right font-mono tabular-nums whitespace-nowrap">
                {{ formatCents(balanceOf(bill)) }} {{ bill.currency_code }}
              </td>
              <td class="px-3 py-2">
                <UiBadge :data-testid="`bill-status-${bill.id}`" :tone="billStatusTone(bill.status)">{{ statusLabel(bill.status) }}</UiBadge>
              </td>
              <td class="px-3 py-2">
                <UiRowActions :label="`Actions for ${bill.bill_no}`" :data-testid="`bill-actions-${bill.id}`" v-slot="{ close }">
                  <DocumentPrintButton :company="slug" :path="`reimbursements/${bill.id}/print`" v-if="bill.bill_type === 'employee_reimbursement'" />
                  <DocumentPrintButton :company="slug" :path="`bills/${bill.id}/print`" v-else />
                  <AttachmentsPanel compact :slug="slug" document-type="bill" :document-id="bill.id" />
                  <button
                    v-if="(bill.status === 'posted' || bill.status === 'partial') && bill.bill_type !== 'employee_reimbursement'"
                    type="button"
                    class="ui-menu-item disabled:opacity-50"
                    :disabled="busy"
                    @click="close(); reconcile(bill.id)"
                  >Close settled balance</button>
                  <button
                    v-if="bill.status === 'draft'"
                    type="button"
                    :data-testid="`post-bill-${bill.id}`"
                    class="ui-menu-item disabled:opacity-50"
                    :disabled="busy"
                    @click="close(); postBill(bill)"
                  >
                    {{ t('billsPost') }}
                  </button>
                  <button
                    v-if="bill.status === 'posted' || bill.status === 'partial'"
                    type="button"
                    :data-testid="`pay-bill-${bill.id}`"
                    class="ui-menu-item disabled:opacity-50"
                    :disabled="busy"
                    @click="close(); openPayment(bill)"
                  >
                    {{ t('billsPay') }}
                  </button>
                  <button
                    v-if="bill.status === 'posted' || bill.status === 'partial'"
                    type="button"
                    :data-testid="`void-bill-${bill.id}`"
                    class="ui-menu-item disabled:opacity-50"
                    :disabled="busy"
                    @click="close(); requestVoid(bill)"
                  >
                    {{ t('billsVoid') }}
                  </button>
                </UiRowActions>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm">
        <button type="button" :class="buttonClass" :disabled="listMeta.page <= 1 || loading" @click="changeBillPage(listMeta.page - 1)">Previous</button>
        <span class="text-muted-foreground">Page {{ listMeta.page }} of {{ listMeta.total_pages }}</span>
        <button type="button" :class="buttonClass" :disabled="listMeta.page >= listMeta.total_pages || loading" @click="changeBillPage(listMeta.page + 1)">Next</button>
      </div>
    </template>
  </AppShell>
</template>
