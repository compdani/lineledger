<script setup lang="ts">
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import UiCombo from '@/components/ui/UiCombo.vue'
import UiPagination from '@/components/ui/UiPagination.vue'
import '@/styles/sales.css'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiRowActions from '@/components/ui/UiRowActions.vue'
import UiContactCombo from '@/components/ui/UiContactCombo'
import { comboOptions } from '@/components/ui/comboOptions'
import DocumentPrintButton from '@/components/DocumentPrintButton.vue'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  ContactsApiError,
  contactsApi,
  type ContactMergeResult,
  type ContactRecord,
  type ContactRole,
  type ContactSavePayload,
  type ContactsApi,
  type ListContactsOptions,
} from '@/contacts/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  currencySettingsApi,
  type CompanyCurrencySettings,
  type CurrencySettingsApi,
} from '@/currencies/api'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import PortalStaffPanel from '@/portal/PortalStaffPanel.vue'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import { accountingApi, centsToDecimalString, formatCents, parseDecimalToCents, type AccountingApi } from '@/accounting/api'
import {
  formAccountOptions,
  formReferenceOptions,
  referenceListsApi,
  type FormAccountOption,
  type PaymentMethodRow,
  type PaymentTermRow,
  type ReferenceListsApi,
  type TaxCodeRow,
} from '@/reference/api'

const props = defineProps<{
  api?: ContactsApi
  currencyApi?: CurrencySettingsApi
  locks?: EditLocksApi
  referenceApi?: Pick<ReferenceListsApi, 'get'>
  accountsApi?: Pick<AccountingApi, 'listAllAccounts'>
  /** Dedicated customer/vendor/employee page: the directory starts on that role. */
  initialRole?: ContactRole
}>()

const api = props.api ?? contactsApi
const currencyApi = props.currencyApi ?? currencySettingsApi
const accountsApi = props.accountsApi ?? accountingApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

type RoleFilter = '' | ContactRole
type ActiveFilter = '' | 'active' | 'inactive'

const roleTabs: Array<{ value: RoleFilter; labelKey: string }> = [
  { value: '', labelKey: 'contactsFilterAll' },
  { value: 'customer', labelKey: 'contactsFilterCustomers' },
  { value: 'vendor', labelKey: 'contactsFilterVendors' },
  { value: 'employee', labelKey: 'contactsFilterEmployees' },
]

const referenceLabels: Record<string, string> = {
  journal_lines: 'contactsRefJournalLines',
  invoices: 'contactsRefInvoices',
  credit_memos: 'contactsRefCreditMemos',
  customer_receipts: 'contactsRefCustomerReceipts',
  bills: 'contactsRefBills',
  bill_payments: 'contactsRefBillPayments',
  deposit_lines: 'contactsRefDepositLines',
}

const directReferenceLabels: Record<string, string> = {
  cheque_lines: 'Check lines',
  cheques: 'Checks',
}

const roleFilter = ref<RoleFilter>(props.initialRole ?? '')
const contactDetail = computed(() => route.params.contact && contacts.value[0]?.is_customer ? contacts.value[0] : undefined)
const customerLayout = computed(() => props.initialRole === 'customer' || Boolean(contactDetail.value?.is_customer))
const pageTitle = computed(() => {
  switch (props.initialRole) {
    case 'customer':
      return t('customersTitle')
    case 'vendor':
      return t('vendorsTitle')
    case 'employee':
      return t('employeesTitle')
    default:
      return t('contactsTitle')
  }
})
const activeFilter = ref<ActiveFilter>('active')
const sortField = ref<'name' | 'open_balance'>(route.query.sort === 'open_balance' ? 'open_balance' : 'name')
const sortDir = ref<'asc' | 'desc'>(route.query.dir === 'desc' ? 'desc' : 'asc')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const search = ref('')

const contacts = ref<ContactRecord[]>([])
const nextAfter = ref<number | null>(null)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')

interface ContactFormState {
  displayName: string
  companyName: string
  firstName: string
  lastName: string
  jobTitle: string
  email: string
  phone: string
  mobile: string
  accountNo: string
  creditLimit: string
  locale: string
  parentId: number | null
  invoiceEmailsEnabled: boolean
  reminderEmailsEnabled: boolean
  taxNumber: string
  isCustomer: boolean
  isVendor: boolean
  track1099: boolean
  isEmployee: boolean
  billingLine1: string
  billingLine2: string
  billingCity: string
  billingRegion: string
  billingPostalCode: string
  billingCountry: string
  shippingLine1: string
  shippingLine2: string
  shippingCity: string
  shippingRegion: string
  shippingPostalCode: string
  shippingCountry: string
  notes: string
  active: boolean
  currencyCode: string
  defaultTermsId: number
  defaultTaxCodeId: number
  preferredPaymentMethodId: number
  defaultExpenseAccountId: number
  openingBalance: string
  openingBalanceDate: string
}

function blankForm(): ContactFormState {
  return {
    displayName: '',
    companyName: '',
    firstName: '',
    lastName: '',
    jobTitle: '',
    email: '',
    phone: '',
    mobile: '',
    accountNo: '',
    creditLimit: '',
    locale: '',
    parentId: null,
    invoiceEmailsEnabled: false,
    reminderEmailsEnabled: false,
    taxNumber: '',
    isCustomer: false,
    isVendor: false,
    track1099: false,
    isEmployee: false,
    billingLine1: '',
    billingLine2: '',
    billingCity: '',
    billingRegion: '',
    billingPostalCode: '',
    billingCountry: '',
    shippingLine1: '',
    shippingLine2: '',
    shippingCity: '',
    shippingRegion: '',
    shippingPostalCode: '',
    shippingCountry: '',
    notes: '',
    active: true,
    currencyCode: '',
    defaultTermsId: 0,
    defaultTaxCodeId: 0,
    preferredPaymentMethodId: 0,
    defaultExpenseAccountId: 0,
    openingBalance: '',
    openingBalanceDate: '',
  }
}

const currencySettings = ref<CompanyCurrencySettings | null>(null)
const pickerCurrencies = ref<{ code: string; label: string }[]>([])
const pickerRole = computed(() => props.initialRole || roleFilter.value)
const pickerError = ref('')
const paymentTerms = ref<PaymentTermRow[]>([])
const taxCodes = ref<TaxCodeRow[]>([])
const paymentMethods = ref<PaymentMethodRow[]>([])
const accounts = ref<FormAccountOption[]>([])
const defaultExpenseAccounts = computed(() =>
  accounts.value.filter((account) => account.active && account.type === 'expense'),
)
const currencyOptions = computed(() => {
  const settings = currencySettings.value
  if (!settings) {
    return pickerCurrencies.value
  }
  const rows = [{ code: settings.home_currency.code, label: settings.home_currency.label }]
  for (const currency of settings.currencies) {
    if (currency.currency_code === settings.home_currency.code) {
      continue
    }
    rows.push({ code: currency.currency_code, label: `${currency.currency_code} — ${currency.name}` })
  }
  return rows
})

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('contactsUnexpectedError')
  },
})
const pendingContact = ref<ContactRecord | null>(null)

const formOpen = ref(false)
const portalContact = ref<ContactRecord | null>(null)
const editing = ref<ContactRecord | null>(null)
const formError = ref('')
const form = reactive<ContactFormState>(blankForm())

const mergeOpen = ref(false)
const mergeSource = ref<ContactRecord | null>(null)
const mergeTargets = ref<ContactRecord[]>([])
const mergeTargetId = ref<number | null>(null)
const mergeResult = ref<ContactMergeResult | null>(null)
const mergeError = ref('')
const mergeLoading = ref(false)
const mergeBusy = ref(false)

const parentOptions = computed(() =>
  contacts.value
    .filter((row) => row.is_customer && row.active && !row.parent_id && row.id !== editing.value?.id)
    .sort((a, b) => a.display_name.localeCompare(b.display_name)),
)

const mergeTargetOptions = computed(() => {
  const source = mergeSource.value
  return [...mergeTargets.value]
    .filter((contact) => !source || contact.id !== source.id)
    .sort(
      (a, b) =>
        a.display_name.localeCompare(b.display_name) || a.id - b.id,
    )
})

const movedEntries = computed(() =>
  Object.entries(mergeResult.value?.moved_references ?? {})
    .filter(([, count]) => count > 0)
    .sort(([a], [b]) => a.localeCompare(b)),
)

const movedTotal = computed(() =>
  movedEntries.value.reduce((total, [, count]) => total + count, 0),
)

function describe(err: unknown): string {
  if (err instanceof ContactsApiError) {
    if (err.status === 0) {
      return t('contactsNetworkError')
    }
    if (err.status === 409) {
      return t('contactsConflict')
    }
    return err.message || t('contactsUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('contactsUnexpectedError')
}

function isConflict(err: unknown): boolean {
  return (
    typeof err === 'object' &&
    err !== null &&
    'status' in err &&
    (err as { status?: unknown }).status === 409
  )
}

function listOptions(): ListContactsOptions {
  const opts: ListContactsOptions = {
    page: listPage.value,
    per_page: 25,
    sort: sortField.value,
    dir: sortDir.value,
  }
  if (roleFilter.value) {
    opts.role = roleFilter.value
  }
  if (activeFilter.value) {
    opts.active = activeFilter.value === 'active'
  }
  const q = search.value.trim()
  if (q) {
    opts.q = q
  }
  return opts
}

function contactQuery(): Record<string, string> {
  const query: Record<string, string> = {}
  if (search.value.trim()) query.q = search.value.trim()
  if (sortField.value !== 'name') query.sort = sortField.value
  if (sortDir.value !== 'asc') query.dir = sortDir.value
  if (listPage.value > 1) query.page = String(listPage.value)
  return query
}

function sortContacts(field: 'name' | 'open_balance'): void {
  if (sortField.value === field) {
    sortDir.value = sortDir.value === 'asc' ? 'desc' : 'asc'
  } else {
    sortField.value = field
    sortDir.value = 'asc'
  }
  listPage.value = 1
  void router.replace({ query: contactQuery() })
  void load()
}

function changeContactPage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: contactQuery() })
  void load()
}

function openBalance(contact: ContactRecord): number {
  const role = roleFilter.value || props.initialRole
  return role === 'customer' || customerLayout.value ? contact.ar_balance_cents ?? 0 : contact.ap_balance_cents ?? 0
}

let listRequest = 0

async function load(): Promise<void> {
  const request = ++listRequest
  const companySlug = slug.value
  loading.value = true
  loadError.value = ''
  try {
    const id = route.params.contact
    if (typeof id === 'string' && /^\d+$/.test(id)) {
      const contact = await api.getContact(companySlug, Number(id))
      if (request !== listRequest) return
      contacts.value = [contact]
      nextAfter.value = null
      return
    }
    const page = await api.listContacts(companySlug, listOptions())
    if (request !== listRequest) return
    contacts.value = page.items
    listMeta.value = page.meta ?? null
    nextAfter.value = null
  } catch (err) {
    if (request === listRequest) loadError.value = describe(err)
  } finally {
    if (request === listRequest) loading.value = false
  }
}


async function applySearch(): Promise<void> {
  listPage.value = 1
  void router.replace({ query: contactQuery() })
  await load()
}

function clearSearch(): void {
  if (!search.value) {
    return
  }
  search.value = ''
  void load()
}

function replaceContact(saved: ContactRecord): void {
  const index = contacts.value.findIndex((contact) => contact.id === saved.id)
  if (index === -1) {
    contacts.value = [...contacts.value, saved]
  } else {
    const next = [...contacts.value]
    next[index] = saved
    contacts.value = next
  }
}

async function openCreate(): Promise<void> {
  await lock.release()
  if (!(await loadReferenceData())) return
  editing.value = null
  pendingContact.value = null
  Object.assign(form, blankForm())
  form.currencyCode = currencyOptions.value[0]?.code ?? ''
  form.openingBalanceDate = new Date().toISOString().slice(0, 10)
  formError.value = ''
  errorText.value = ''
  formOpen.value = true
}

async function openEdit(contact: ContactRecord, leaseHeld = false): Promise<void> {
  errorText.value = ''
  statusText.value = ''
  if (!leaseHeld) {
    pendingContact.value = contact
    const claimed = await lock.begin(slug.value, 'contacts', contact.record_id ?? '')
    if (!claimed) {
      return
    }
  }
  pendingContact.value = null
  if (!(await loadReferenceData())) {
    await lock.release()
    return
  }
  editing.value = contact
  Object.assign(form, {
    displayName: contact.display_name,
    companyName: contact.company_name,
    firstName: contact.first_name,
    lastName: contact.last_name,
    jobTitle: contact.job_title ?? '',
    email: contact.email,
    phone: contact.phone,
    mobile: contact.mobile ?? '',
    accountNo: contact.account_no ?? '',
    creditLimit: contact.credit_limit_cents ? centsToDecimalString(contact.credit_limit_cents) : '',
    locale: contact.locale ?? '',
    parentId: contact.parent_id || null,
    invoiceEmailsEnabled: contact.invoice_emails_enabled ?? false,
    reminderEmailsEnabled: contact.reminder_emails_enabled ?? false,
    taxNumber: contact.tax_number,
    isCustomer: contact.is_customer,
    isVendor: contact.is_vendor,
    track1099: contact.track_1099 ?? false,
    isEmployee: contact.is_employee,
    billingLine1: contact.billing_line1,
    billingLine2: contact.billing_line2,
    billingCity: contact.billing_city,
    billingRegion: contact.billing_region,
    billingPostalCode: contact.billing_postal_code,
    billingCountry: contact.billing_country,
    shippingLine1: contact.shipping_line1,
    shippingLine2: contact.shipping_line2,
    shippingCity: contact.shipping_city,
    shippingRegion: contact.shipping_region,
    shippingPostalCode: contact.shipping_postal_code,
    shippingCountry: contact.shipping_country,
    notes: contact.notes,
    active: contact.active,
    currencyCode: contact.currency_code || currencyOptions.value[0]?.code || '',
    defaultTermsId: contact.default_terms_id ?? 0,
    defaultTaxCodeId: contact.default_tax_code_id ?? 0,
    preferredPaymentMethodId: contact.preferred_payment_method_id ?? 0,
    defaultExpenseAccountId: contact.default_expense_account_id ?? 0,
    openingBalance: '',
    openingBalanceDate: '',
  } satisfies ContactFormState)
  formError.value = ''
  errorText.value = ''
  formOpen.value = true
}

function closeForm(): void {
  formOpen.value = false
  editing.value = null
  formError.value = ''
  void lock.release()
}

async function takeOverContactLock(): Promise<void> {
  const contact = pendingContact.value
  if (!contact) {
    return
  }
  const claimed = await lock.takeOver(slug.value, 'contacts', contact.record_id ?? '')
  if (!claimed) {
    return
  }
  pendingContact.value = null
  await openEdit(contact, true)
}

function buildPayload(): ContactSavePayload {
  return {
    display_name: form.displayName.trim(),
    company_name: form.companyName.trim(),
    first_name: form.firstName.trim(),
    last_name: form.lastName.trim(),
    job_title: form.jobTitle.trim(),
    email: form.email.trim(),
    phone: form.phone.trim(),
    mobile: form.mobile.trim(),
    account_no: form.accountNo.trim(),
    ...(form.creditLimit.trim() ? { credit_limit_cents: parseDecimalToCents(form.creditLimit) ?? 0 } : {}),
    locale: form.locale,
    invoice_emails_enabled: form.invoiceEmailsEnabled,
    reminder_emails_enabled: form.reminderEmailsEnabled,
    tax_number: form.taxNumber.trim(),
    is_customer: form.isCustomer,
    is_vendor: form.isVendor,
    ...(form.isVendor ? { track_1099: form.track1099 } : {}),
    is_employee: form.isEmployee,
    billing_line1: form.billingLine1.trim(),
    billing_line2: form.billingLine2.trim(),
    billing_city: form.billingCity.trim(),
    billing_region: form.billingRegion.trim(),
    billing_postal_code: form.billingPostalCode.trim(),
    billing_country: form.billingCountry.trim(),
    shipping_line1: form.shippingLine1.trim(),
    shipping_line2: form.shippingLine2.trim(),
    shipping_city: form.shippingCity.trim(),
    shipping_region: form.shippingRegion.trim(),
    shipping_postal_code: form.shippingPostalCode.trim(),
    shipping_country: form.shippingCountry.trim(),
    notes: form.notes.trim(),
    active: form.active,
    currency_code: form.currencyCode,
    default_terms_id: form.defaultTermsId || 0,
    default_tax_code_id: form.defaultTaxCodeId || 0,
    preferred_payment_method_id: form.preferredPaymentMethodId || 0,
    default_expense_account_id: form.defaultExpenseAccountId || 0,
    parent_id: form.parentId || 0,
    ...(!editing.value && form.isCustomer && form.openingBalance.trim()
      ? {
          opening_balance_cents: parseDecimalToCents(form.openingBalance) ?? 0,
          opening_balance_date: form.openingBalanceDate,
        }
      : {}),
  }
}

async function submitForm(): Promise<void> {
  formError.value = ''
  if (!form.displayName.trim()) {
    formError.value = t('contactsDisplayNameRequired')
    return
  }
  if (!form.isCustomer && !form.isVendor && !form.isEmployee) {
    formError.value = t('contactsRoleRequired')
    return
  }

  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    const payload = buildPayload()
    const saved = editing.value
      ? await api.updateContact(slug.value, editing.value.id, {
          ...payload,
          expected_updated: editing.value.updated,
        })
      : await api.createContact(slug.value, payload)
    replaceContact(saved)
    statusText.value = editing.value
      ? t('contactsUpdated', { name: saved.display_name })
      : t('contactsCreated', { name: saved.display_name })
    closeForm()
  } catch (err) {
    if (isConflict(err)) {
      formError.value = t('contactsConflict')
    } else {
      errorText.value = describe(err)
    }
  } finally {
    busy.value = false
  }
}

async function listAllContacts(): Promise<ContactRecord[]> {
  const all: ContactRecord[] = []
  const seen = new Set<number>()
  let after: number | undefined
  for (let page = 0; page < 200; page += 1) {
    const result = await api.listContacts(slug.value, {
      limit: 100,
      ...(after === undefined ? {} : { after }),
    })
    for (const contact of result.items) {
      if (!seen.has(contact.id)) {
        seen.add(contact.id)
        all.push(contact)
      }
    }
    const next = result.next_after
    if (next === null || next === undefined || next === after) {
      break
    }
    after = next
  }
  return all
}

function openMerge(contact: ContactRecord): void {
  mergeSource.value = contact
  mergeTargets.value = []
  mergeTargetId.value = null
  mergeResult.value = null
  mergeError.value = ''
  mergeOpen.value = true
  void loadMergeTargets()
}

async function loadMergeTargets(): Promise<void> {
  mergeLoading.value = true
  try {
    mergeTargets.value = await listAllContacts()
  } catch (err) {
    mergeError.value = describe(err)
  } finally {
    mergeLoading.value = false
  }
}

function closeMerge(): void {
  mergeOpen.value = false
  mergeSource.value = null
  mergeTargets.value = []
  mergeTargetId.value = null
  mergeResult.value = null
  mergeError.value = ''
  mergeBusy.value = false
}

async function confirmMerge(): Promise<void> {
  const source = mergeSource.value
  const targetId = mergeTargetId.value
  if (!source || targetId === null || targetId === source.id) {
    mergeError.value = t('contactsMergePickTarget')
    return
  }

  mergeBusy.value = true
  mergeError.value = ''
  try {
    const result = await api.mergeContact(slug.value, source.id, targetId)
    mergeResult.value = result
    statusText.value = t('contactsMerged', {
      source: source.display_name,
      target: result.target.display_name,
    })
    await load()
  } catch (err) {
    mergeError.value = isConflict(err) ? t('contactsMergeConflict') : describe(err)
  } finally {
    mergeBusy.value = false
  }
}

function mergeTargetLabel(contact: ContactRecord): string {
  return contact.email ? `${contact.display_name} — ${contact.email}` : contact.display_name
}

function referenceLabel(table: string): string {
  if (directReferenceLabels[table]) return directReferenceLabels[table]
  const key = referenceLabels[table]
  return key ? t(key) : table.replace(/_/g, ' ')
}

watch([roleFilter, activeFilter], () => {
  void load()
})
watch(
  () => props.initialRole,
  (role) => {
    roleFilter.value = role ?? ''
  },
)
watch([() => route.params.company, () => route.params.contact], () => {
  closeForm()
  closeMerge()
  contacts.value = []
  nextAfter.value = null
  void load()
})

onMounted(() => {
  void load()
  const newName = route.query.new
  if (props.initialRole && typeof newName === 'string' && newName.trim()) {
    void openCreate().then(() => { form.displayName = newName.trim().slice(0, 255) })
  }
})

async function loadReferenceData(): Promise<boolean> {
  const companySlug = slug.value
  const purpose = pickerRole.value === 'vendor' ? 'vendors' : pickerRole.value === 'customer' ? 'customers' : null
  pickerError.value = ''
  if (!purpose && !props.referenceApi) {
    if (props.currencyApi) currencySettings.value = await currencyApi.getSettings(companySlug)
    return true
  }
  const reference = props.referenceApi ?? formReferenceOptions(purpose!)
  try {
    const [terms, codes, methods, accountRows, currencies] = await Promise.all([
      reference.get<PaymentTermRow>(companySlug, 'payment-terms'),
      reference.get<TaxCodeRow>(companySlug, 'tax-codes'),
      purpose !== 'vendors' || props.referenceApi ? reference.get<PaymentMethodRow>(companySlug, 'payment-methods') : undefined,
      props.accountsApi ? accountsApi.listAllAccounts(companySlug) :
        purpose === 'vendors' ? formAccountOptions(companySlug, purpose) : Promise.resolve([]),
      props.currencyApi || !purpose ? undefined : referenceListsApi.formOptions<{ code: string }>(companySlug, purpose, 'currencies'),
    ])
    paymentTerms.value = terms.items.filter((row) => row.is_active)
    taxCodes.value = codes.items.filter((row) => row.is_active)
    paymentMethods.value = (methods?.items ?? []).filter((row) => row.is_active)
    accounts.value = accountRows
    pickerCurrencies.value = (currencies?.items ?? []).map(({ code }) => ({ code, label: code }))
    if (props.currencyApi) currencySettings.value = await currencyApi.getSettings(companySlug)
    return true
  } catch (err) {
    pickerError.value = describe(err)
    return false
  }
}
const { scheduleSearch, searchNow } = useSalesListSearch(applySearch)
</script>

<template>
  <AppShell>
    <RouterLink v-if="contactDetail?.is_customer" :to="`/${slug}/customers`" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline">
      <UiIcon name="chevron-left" /> Customers
    </RouterLink>
    <UiPageHeader :title="contactDetail?.display_name || pageTitle"
      :subtitle="customerLayout ? undefined : company?.name"
      :description="contactDetail ? undefined : customerLayout ? 'People and companies you invoice.' : t('contactsIntro')"
    >
      <button
        v-if="!contactDetail"
        type="button"
        data-testid="new-contact"
        class="ui-button ui-button-primary"
        :disabled="busy"
        @click="openCreate"
      >
        <UiIcon name="plus" /> {{ customerLayout ? 'New customer' : t('contactsNew') }}
      </button>
    </UiPageHeader>

    <div class="mt-4 space-y-3">
      <Notice v-if="pickerError" kind="error" :message="pickerError" />
    <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <div
        v-if="lock.blocked.value || lock.state.value === 'lost'"
        class="rounded-lg border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900"
        data-testid="contact-lock-banner"
      >
        <p class="font-medium">{{ t('editLockHeldTitle') }}</p>
        <p class="mt-1">{{ lock.message.value || t('editLockExpired') }}</p>
        <button
          v-if="lock.blocked.value"
          type="button"
          class="mt-3 inline-flex h-9 items-center rounded-md border border-amber-400 px-3 text-sm font-medium"
          data-testid="contact-take-over"
          @click="takeOverContactLock"
        >
          {{ t('editLockTakeOver') }}
        </button>
      </div>
    </div>

    <component
      :is="customerLayout ? UiModal : 'div'"
      v-if="formOpen"
      v-bind="customerLayout ? { open: true, label: editing ? 'Edit customer' : 'New customer', class: 'max-w-3xl' } : {}"
      @close="closeForm"
    >
      <form
        :class="customerLayout ? 'p-5 sm:p-6' : 'mt-6 ui-card bg-card p-5'"
        data-testid="contact-form"
        @submit.prevent="submitForm"
      >
        <h2 class="text-lg font-semibold">
          {{ customerLayout ? (editing ? 'Edit customer' : 'New customer') : (editing ? t('contactsFormEditTitle') : t('contactsFormCreateTitle')) }}
        </h2>
        <Notice v-if="formError" kind="error" :message="formError" class="mt-3" />
        <div class="mt-4 grid gap-4 sm:grid-cols-2">
          <div class="sm:col-span-2">
            <label class="text-sm font-medium" for="contact-display-name">
              {{ t('contactsDisplayName') }}
            </label>
            <input
              id="contact-display-name"
              v-model="form.displayName"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-company-name">
              {{ t('contactsCompanyName') }}
            </label>
            <input
              id="contact-company-name"
              v-model="form.companyName"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-tax-number">
              {{ t('contactsTaxNumber') }}
            </label>
            <input
              id="contact-tax-number"
              v-model="form.taxNumber"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div v-if="currencyOptions.length > 0">
            <label class="text-sm font-medium" for="contact-currency">
              {{ t('contactsCurrency') }}
            </label>
            <select
              id="contact-currency"
              v-model="form.currencyCode"
              data-testid="contact-currency"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option v-for="option in currencyOptions" :key="option.code" :value="option.code">
                {{ option.label }}
              </option>
            </select>
            <p class="mt-1 text-xs text-muted-foreground">{{ t('contactsCurrencyHint') }}</p>
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-first-name">
              {{ t('contactsFirstName') }}
            </label>
            <input
              id="contact-first-name"
              v-model="form.firstName"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-last-name">
              {{ t('contactsLastName') }}
            </label>
            <input
              id="contact-last-name"
              v-model="form.lastName"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-job-title">{{ t('contactsJobTitle') }}</label>
            <input
              id="contact-job-title"
              v-model="form.jobTitle"
              data-testid="contact-job-title"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-email">{{ t('contactsEmail') }}</label>
            <input
              id="contact-email"
              v-model="form.email"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="email"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-phone">{{ t('contactsPhone') }}</label>
            <input
              id="contact-phone"
              v-model="form.phone"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="tel"
              autocomplete="off"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-mobile">{{ t('contactsMobile') }}</label>
            <input
              id="contact-mobile"
              v-model="form.mobile"
              data-testid="contact-mobile"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="tel"
              autocomplete="off"
            />
          </div>
          <div v-if="form.isVendor">
            <label class="text-sm font-medium" for="contact-account-no">{{ t('contactsAccountNo') }}</label>
            <input
              id="contact-account-no"
              v-model="form.accountNo"
              data-testid="contact-account-no"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              type="text"
              autocomplete="off"
            />
          </div>
          <div v-if="form.isCustomer">
            <label class="text-sm font-medium" for="contact-credit-limit">{{ t('contactsCreditLimit') }}</label>
            <input
              id="contact-credit-limit"
              v-model="form.creditLimit"
              data-testid="contact-credit-limit"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-right font-mono"
              type="text"
              inputmode="decimal"
            />
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-locale">{{ t('contactsLocale') }}</label>
            <select
              id="contact-locale"
              v-model="form.locale"
              data-testid="contact-locale"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option value="">{{ t('contactsLocaleDefault') }}</option>
              <option value="en">{{ t('contactsLocaleEnglish') }}</option>
            </select>
          </div>
          <div v-if="form.isCustomer">
            <label class="text-sm font-medium" for="contact-parent">{{ t('contactsParent') }}</label>
            <UiContactCombo v-if="customerLayout"
              id="contact-parent"
              v-model="form.parentId"
              data-testid="contact-parent"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              :options="comboOptions(parentOptions, (row) => ({ value: row.id, label: row.display_name }), { value: null, label: t('contactsParentNone') })" placeholder="Search customers…"
            />
            <select v-else
              id="contact-parent"
              v-model.number="form.parentId"
              data-testid="contact-parent"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="null">{{ t('contactsParentNone') }}</option>
              <option v-for="row in parentOptions" :key="row.id" :value="row.id">{{ row.display_name }}</option>
            </select>
          </div>
        </div>

        <div v-if="form.isCustomer" class="mt-4 space-y-2 rounded-md border border-border p-4">
          <p class="text-sm font-medium">{{ t('contactsEmailPreferences') }}</p>
          <label class="flex items-center gap-2 text-sm">
            <input v-model="form.invoiceEmailsEnabled" data-testid="contact-invoice-emails" type="checkbox" />
            {{ t('contactsInvoiceEmails') }}
          </label>
          <label class="flex items-center gap-2 text-sm">
            <input v-model="form.reminderEmailsEnabled" data-testid="contact-reminder-emails" type="checkbox" />
            {{ t('contactsReminderEmails') }}
          </label>
        </div>

        <fieldset class="mt-5">
          <legend class="text-sm font-medium">{{ t('contactsRoles') }}</legend>
          <div class="mt-2 flex flex-wrap gap-4 text-sm">
            <label class="flex items-center gap-2">
              <input
                v-model="form.isCustomer"
                data-testid="contact-role-customer"
                type="checkbox"
              />
              {{ t('contactsRoleCustomer') }}
            </label>
            <label class="flex items-center gap-2">
              <input v-model="form.isVendor" data-testid="contact-role-vendor" type="checkbox" />
              {{ t('contactsRoleVendor') }}
            </label>
            <label class="flex items-center gap-2">
              <input v-model="form.isEmployee" data-testid="contact-role-employee" type="checkbox" />
              {{ t('contactsRoleEmployee') }}
            </label>
          </div>
        </fieldset>

        <label v-if="form.isVendor" class="mt-4 flex items-center gap-2 text-sm">
          <input v-model="form.track1099" data-testid="contact-track-1099" type="checkbox" />
          {{ t('contactsTrack1099') }}
        </label>

        <div class="mt-5 grid gap-5 sm:grid-cols-2">
          <fieldset class="rounded-md border border-border p-4">
            <legend class="px-1 text-sm font-medium">{{ t('contactsBillingHeading') }}</legend>
            <div class="space-y-3">
              <div>
                <label class="text-xs text-muted-foreground" for="contact-billing-line1">
                  {{ t('contactsAddressLine1') }}
                </label>
                <input
                  id="contact-billing-line1"
                  v-model="form.billingLine1"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-billing-line2">
                  {{ t('contactsAddressLine2') }}
                </label>
                <input
                  id="contact-billing-line2"
                  v-model="form.billingLine2"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-billing-city">
                  {{ t('contactsCity') }}
                </label>
                <input
                  id="contact-billing-city"
                  v-model="form.billingCity"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-billing-region">
                  State
                </label>
                <input
                  id="contact-billing-region"
                  v-model="form.billingRegion"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-billing-postal-code">
                  ZIP code
                </label>
                <input
                  id="contact-billing-postal-code"
                  v-model="form.billingPostalCode"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-billing-country">
                  {{ t('contactsCountry') }}
                </label>
                <input
                  id="contact-billing-country"
                  v-model="form.billingCountry"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
            </div>
          </fieldset>

          <fieldset class="rounded-md border border-border p-4">
            <legend class="px-1 text-sm font-medium">{{ t('contactsShippingHeading') }}</legend>
            <div class="space-y-3">
              <div>
                <label class="text-xs text-muted-foreground" for="contact-shipping-line1">
                  {{ t('contactsAddressLine1') }}
                </label>
                <input
                  id="contact-shipping-line1"
                  v-model="form.shippingLine1"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-shipping-line2">
                  {{ t('contactsAddressLine2') }}
                </label>
                <input
                  id="contact-shipping-line2"
                  v-model="form.shippingLine2"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-shipping-city">
                  {{ t('contactsCity') }}
                </label>
                <input
                  id="contact-shipping-city"
                  v-model="form.shippingCity"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-shipping-region">
                  State
                </label>
                <input
                  id="contact-shipping-region"
                  v-model="form.shippingRegion"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-shipping-postal-code">
                  ZIP code
                </label>
                <input
                  id="contact-shipping-postal-code"
                  v-model="form.shippingPostalCode"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
              <div>
                <label class="text-xs text-muted-foreground" for="contact-shipping-country">
                  {{ t('contactsCountry') }}
                </label>
                <input
                  id="contact-shipping-country"
                  v-model="form.shippingCountry"
                  class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-sm"
                  type="text"
                  autocomplete="off"
                />
              </div>
            </div>
          </fieldset>
        </div>

        <div v-if="pickerRole === 'customer' || pickerRole === 'vendor'" class="mt-5 grid gap-4 sm:grid-cols-2">
          <div>
            <label class="text-sm font-medium" for="contact-default-terms">{{ t('contactsDefaultTerms') }}</label>
            <select
              id="contact-default-terms"
              v-model.number="form.defaultTermsId"
              data-testid="contact-default-terms"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="0">{{ t('contactsDefaultNone') }}</option>
              <option v-for="term in paymentTerms" :key="term.id" :value="term.id">{{ term.name }}</option>
            </select>
          </div>
          <div>
            <label class="text-sm font-medium" for="contact-default-tax">{{ t('contactsDefaultTaxCode') }}</label>
            <UiCombo v-if="customerLayout"
              id="contact-default-tax"
              v-model="form.defaultTaxCodeId"
              data-testid="contact-default-tax"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
              :options="comboOptions(taxCodes, (code) => ({ value: code.id, label: `${code.code} — ${code.name}` }), { value: 0, label: t('contactsDefaultNone') })" placeholder="Search tax codes…"
            />
            <select v-else
              id="contact-default-tax"
              v-model.number="form.defaultTaxCodeId"
              data-testid="contact-default-tax"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="0">{{ t('contactsDefaultNone') }}</option>
              <option v-for="code in taxCodes" :key="code.id" :value="code.id">
                {{ code.code }} — {{ code.name }}
              </option>
            </select>
          </div>
          <div v-if="pickerRole === 'customer'">
            <label class="text-sm font-medium" for="contact-default-method">{{ t('contactsDefaultPaymentMethod') }}</label>
            <select
              id="contact-default-method"
              v-model.number="form.preferredPaymentMethodId"
              data-testid="contact-default-method"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="0">{{ t('contactsDefaultNone') }}</option>
              <option v-for="method in paymentMethods" :key="method.id" :value="method.id">
                {{ method.name }}
              </option>
            </select>
          </div>
          <div v-if="form.isVendor">
            <label class="text-sm font-medium" for="contact-default-expense">{{ t('contactsDefaultExpenseAccount') }}</label>
            <select
              id="contact-default-expense"
              v-model.number="form.defaultExpenseAccountId"
              data-testid="contact-default-expense"
              class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            >
              <option :value="0">{{ t('contactsDefaultNone') }}</option>
              <option v-for="account in defaultExpenseAccounts" :key="account.id" :value="account.id">
                {{ account.code }} — {{ account.name }}
              </option>
            </select>
          </div>
        </div>

        <div
          v-if="!editing && form.isCustomer"
          class="mt-5 space-y-3 rounded-md border border-border p-4"
          data-testid="contact-opening-balance"
        >
          <p class="text-sm font-medium">{{ t('contactsOpeningBalance') }}</p>
          <p class="text-xs text-muted-foreground">{{ t('contactsOpeningBalanceHint') }}</p>
          <div class="grid gap-3 sm:grid-cols-2">
            <div>
              <label class="text-xs text-muted-foreground" for="contact-opening-balance">
                {{ t('contactsOpeningBalanceAmount') }}
              </label>
              <input
                id="contact-opening-balance"
                v-model="form.openingBalance"
                data-testid="contact-opening-balance-amount"
                class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2 text-right font-mono"
                type="text"
                inputmode="decimal"
              />
            </div>
            <div>
              <label class="text-xs text-muted-foreground" for="contact-opening-balance-date">
                {{ t('contactsOpeningBalanceDate') }}
              </label>
              <input
                id="contact-opening-balance-date"
                v-model="form.openingBalanceDate"
                data-testid="contact-opening-balance-date"
                class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
                type="date"
              />
            </div>
          </div>
        </div>

        <div class="mt-5">
          <label class="text-sm font-medium" for="contact-notes">{{ t('contactsNotes') }}</label>
          <textarea
            id="contact-notes"
            v-model="form.notes"
            class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
            rows="3"
          />
        </div>

        <label class="mt-4 flex items-center gap-2 text-sm">
          <input v-model="form.active" data-testid="contact-active" type="checkbox" />
          {{ t('contactsActiveLabel') }}
        </label>

        <div v-if="editing" class="mt-4 border-t border-border pt-4" data-testid="contact-attachments">
          <AttachmentsPanel document-type="contact" :document-id="editing.id" :slug="slug" />
        </div>

        <div class="mt-5 flex flex-wrap justify-end gap-2">
          <button
            type="submit"
            data-testid="save-contact"
            class="ui-button ui-button-primary"
            :disabled="busy"
          >
            {{ t('contactsSave') }}
          </button>
          <button
            type="button"
            data-testid="cancel-contact"
            class="ui-button ui-button-outline"
            @click="closeForm"
          >
            {{ t('contactsCancel') }}
          </button>
        </div>
      </form>
    </component>

    <div v-if="!contactDetail" class="mt-2 flex min-w-0 flex-wrap items-end gap-3">
      <component :is="customerLayout ? 'details' : 'div'" :class="customerLayout ? 'order-last' : undefined">
        <summary v-if="customerLayout" class="ui-button ui-button-ghost cursor-pointer">Contact roles</summary>
        <div class="flex flex-wrap gap-2" role="tablist" :aria-label="t('contactsRoleFilter')">
          <button
            v-for="tab in roleTabs"
            :key="tab.value || 'all'"
            type="button"
            role="tab"
            :aria-selected="roleFilter === tab.value"
            :data-testid="`filter-role-${tab.value || 'all'}`"
            class="inline-flex h-9 items-center justify-center rounded-md border px-3 text-sm font-medium"
            :class="
              roleFilter === tab.value
                ? 'border-primary bg-primary text-primary-foreground'
                : 'border-border bg-card text-foreground'
            "
            @click="roleFilter = tab.value"
          >
            {{ t(tab.labelKey) }}
          </button>
        </div>

      </component>
      <div class="flex min-w-0 flex-wrap items-end gap-3">
        <div>
          <label class="text-xs text-muted-foreground" for="contact-active-filter">
            {{ t('contactsStatusFilter') }}
          </label>
          <select
            id="contact-active-filter"
            v-model="activeFilter"
            data-testid="active-filter"
            class="mt-1 block h-9 rounded-md border border-border bg-card px-3 text-sm"
          >
            <option value="">{{ t('contactsFilterAll') }}</option>
            <option value="active">{{ t('contactsFilterActive') }}</option>
            <option value="inactive">{{ t('contactsFilterInactive') }}</option>
          </select>
        </div>
        <form class="flex min-w-0 flex-wrap items-end gap-2" data-testid="contact-search-form" @submit.prevent="searchNow">
          <div class="min-w-0">
            <label class="sr-only" for="contact-search">
              {{ t('contactsSearch') }}
            </label>
            <input
              id="contact-search"
              v-model="search"
              data-testid="contact-search"
              class="mt-1 block h-9 rounded-md border border-border bg-card px-3 text-sm"
              type="search"
              :placeholder="customerLayout ? 'Search name or email…' : t('contactsSearch')"
              autocomplete="off"
              @input="customerLayout && scheduleSearch()"
            />
          </div>
          <button
            type="submit"
            data-testid="contact-search-submit"
            class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
          >
            {{ t('contactsSearchSubmit') }}
          </button>
          <button
            v-if="search"
            type="button"
            data-testid="contact-search-clear"
            class="inline-flex h-9 items-center justify-center rounded-md border border-border bg-card px-3 text-sm font-medium"
            @click="clearSearch"
          >
            {{ t('contactsSearchClear') }}
          </button>
        </form>

      </div>
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('contactsLoading') }}</p>

    <template v-else>
      <p
        v-if="!contacts.length"
        class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
      >
        {{ customerLayout ? 'No customers yet.' : t('contactsEmpty') }}
      </p>

      <section v-else-if="contactDetail" class="ui-card max-w-3xl p-5" data-testid="contact-detail">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0">
            <h2 class="font-semibold">Contact details</h2>
            <p v-if="contactDetail.company_name" class="mt-1 text-sm text-muted-foreground break-words">{{ contactDetail.company_name }}</p>
          </div>
          <button class="ui-button ui-button-outline" type="button" data-testid="edit-contact" @click="openEdit(contactDetail)">Edit</button>
        </div>
        <dl class="mt-4 grid gap-4 text-sm sm:grid-cols-2">
          <div class="min-w-0"><dt class="text-muted-foreground">Email</dt><dd class="break-all">{{ contactDetail.email || '—' }}</dd></div>
          <div><dt class="text-muted-foreground">Phone</dt><dd>{{ contactDetail.phone || '—' }}</dd></div>
          <div><dt class="text-muted-foreground">Billing address</dt><dd>{{ [contactDetail.billing_line1, contactDetail.billing_line2, contactDetail.billing_city, contactDetail.billing_region, contactDetail.billing_postal_code].filter(Boolean).join(', ') || '—' }}</dd></div>
          <div><dt class="text-muted-foreground">Status</dt><dd>{{ contactDetail.active ? t('contactsActiveBadge') : t('contactsInactiveBadge') }}</dd></div>
        </dl>
        <p v-if="contactDetail.notes" class="mt-4 text-sm whitespace-pre-wrap">{{ contactDetail.notes }}</p>
        <div class="mt-4 flex flex-wrap gap-2 border-t border-border pt-4">
          <RouterLink :to="`/${slug}/customers/${contactDetail.id}/statement`" class="ui-button ui-button-outline" data-testid="contact-statement-link">Statement…</RouterLink>
          <button type="button" class="ui-button ui-button-ghost" data-testid="portal-contact" @click="portalContact = contactDetail">Customer portal</button>
          <button type="button" class="ui-button ui-button-ghost" data-testid="merge-contact" @click="openMerge(contactDetail)">Merge…</button>
          <DocumentPrintButton :company="slug" :path="`customers/${contactDetail.id}/statement/print`" label="Print statement" />
          <DocumentPrintButton :company="slug" :path="`customers/${contactDetail.id}/statement/download`" download label="Download statement" />
          <RouterLink v-if="contactDetail.is_vendor" :to="`/${slug}/reports/vendor-activity?contact=${contactDetail.id}`"
            class="ui-button ui-button-ghost" data-testid="contact-vendor-activity-link">{{ t('contactsVendorActivity') }}</RouterLink>
        </div>
      </section>
      <div v-else class="mt-4 ui-card" :class="customerLayout ? 'sales-card-list' : 'overflow-x-auto'">
        <table class="ui-table" :class="customerLayout ? 'sales-customer-table' : undefined" role="table" data-testid="contacts-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-3 py-2 font-medium">
                <button type="button" data-testid="contacts-sort-name" class="underline-offset-2 hover:underline" @click="sortContacts('name')">{{ t('contactsColName') }}</button>
              </th>
              <th v-if="!customerLayout" class="px-3 py-2 font-medium">{{ t('contactsColRoles') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('contactsColEmail') }}</th>
              <th class="px-3 py-2 font-medium">{{ t('contactsColPhone') }}</th>
              <th v-if="!customerLayout" class="px-3 py-2 font-medium">{{ t('contactsColStatus') }}</th>
              <th class="px-3 py-2 text-right font-medium">
                <button type="button" data-testid="contacts-sort-open-balance" class="underline-offset-2 hover:underline" @click="sortContacts('open_balance')">{{ t('contactsColOpenBalance') }}</button>
              </th>
              <th class="px-3 py-2 text-right font-medium">{{ t('contactsColActions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="contact in contacts"
              :key="contact.id"
              class="border-t border-border"
              :data-testid="`contact-row-${contact.id}`"
            >
              <td data-card="title" class="px-3 py-2 break-words">
                <RouterLink v-if="customerLayout" :to="`/${slug}/contacts/${contact.id}`" class="font-medium hover:underline" data-testid="contact-detail-link">{{ contact.display_name }}</RouterLink>
                <span v-else class="font-medium">{{ contact.display_name }}</span>
                <span v-if="contact.company_name" class="block text-xs text-muted-foreground">
                  {{ contact.company_name }}
                </span>
                <p v-if="customerLayout && contact.parent_name" class="text-xs text-muted-foreground">Sub-customer of {{ contact.parent_name }}</p>
                <span v-if="customerLayout && !contact.active" class="text-xs text-muted-foreground">{{ t('contactsInactiveBadge') }}</span>
              </td>
              <td v-if="!customerLayout" class="px-3 py-2">
                <div class="flex flex-wrap gap-1">
                  <span
                    v-if="contact.is_customer"
                    class="rounded-full border border-border px-2 py-0.5 text-xs"
                  >
                    {{ t('contactsRoleCustomer') }}
                  </span>
                  <span
                    v-if="contact.is_vendor"
                    class="rounded-full border border-border px-2 py-0.5 text-xs"
                  >
                    {{ t('contactsRoleVendor') }}
                  </span>
                  <span
                    v-if="contact.is_employee"
                    class="rounded-full border border-border px-2 py-0.5 text-xs"
                  >
                    {{ t('contactsRoleEmployee') }}
                  </span>
                </div>
              </td>
              <td data-card="detail" :title="contact.email" class="px-3 py-2 break-all text-muted-foreground lg:truncate">{{ contact.email || '—' }}</td>
              <td data-card="detail" class="px-3 py-2 whitespace-nowrap text-muted-foreground">{{ contact.phone || '—' }}</td>
              <td v-if="!customerLayout" class="px-3 py-2">
                <span
                  v-if="contact.active"
                  class="rounded-full bg-positive-bg px-2 py-0.5 text-xs text-positive"
                >
                  {{ t('contactsActiveBadge') }}
                </span>
                <span v-else class="rounded-full bg-muted px-2 py-0.5 text-xs text-muted-foreground">
                  {{ t('contactsInactiveBadge') }}
                </span>
              </td>
              <td data-card="amount" class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">
                <RouterLink v-if="customerLayout" :to="`/${slug}/customers/${contact.id}/statement`" class="hover:underline" data-testid="contact-open-balance" title="Generate a statement">{{ formatCents(openBalance(contact)) }}</RouterLink>
                <span v-else>{{ formatCents(openBalance(contact)) }}</span>
              </td>
              <td data-card="badge" class="px-3 py-2 text-right">
                <component :is="customerLayout ? UiRowActions : 'div'"
                  v-bind="customerLayout ? { label: `Actions for ${contact.display_name}`, testid: 'customer-actions-button' } : { class: 'flex flex-wrap justify-end gap-3' }">

                  <RouterLink
                    v-if="contact.is_customer"
                    :to="`/${slug}/customers/${contact.id}/statement`"
                    data-testid="contact-statement-link"
                    :class="customerLayout ? 'ui-menu-item' : 'text-sm font-medium text-primary hover:underline'"
                  >{{ customerLayout ? 'Statement…' : t('contactsStatement') }}</RouterLink>
                  <RouterLink
                    v-if="contact.is_vendor"
                    :to="`/${slug}/reports/vendor-activity?contact=${contact.id}`"
                    data-testid="contact-vendor-activity-link"
                    :class="customerLayout ? 'ui-menu-item' : 'text-sm font-medium text-primary hover:underline'"
                  >{{ t('contactsVendorActivity') }}</RouterLink>
                  <DocumentPrintButton :company="slug" :path="`customers/${contact.id}/statement/print`" v-if="contact.is_customer" label="Print statement" />
                  <DocumentPrintButton :company="slug" :path="`customers/${contact.id}/statement/download`" v-if="contact.is_customer" download label="Download statement" />
                  <button
                    v-if="contact.is_customer"
                    type="button"
                    data-testid="portal-contact"
                    :class="customerLayout ? 'ui-menu-item' : 'text-sm font-medium text-primary hover:underline'"
                    @click="portalContact = contact"
                  >
                    {{ t('portalStaffTitle') }}
                  </button>
                  <button
                    type="button"
                    data-testid="edit-contact"
                    :class="customerLayout ? 'ui-menu-item' : 'text-sm font-medium text-primary hover:underline'"
                    @click="openEdit(contact)"
                  >
                    {{ t('contactsEdit') }}
                  </button>
                  <button
                    type="button"
                    data-testid="merge-contact"
                    :class="customerLayout ? 'ui-menu-item' : 'text-sm font-medium text-primary hover:underline'"
                    @click="openMerge(contact)"
                  >
                    {{ customerLayout ? 'Merge…' : t('contactsMerge') }}
                  </button>
                </component>
              </td>
            </tr>
          </tbody>
        </table>
      </div>


      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="loading" data-testid="contacts-pagination" previous-testid="contacts-previous" next-testid="contacts-next"
        @change="changeContactPage"
      />
    </template>

    <PortalStaffPanel
      v-if="portalContact"
      :slug="slug"
      :contact="portalContact"
      @close="portalContact = null"
    />

    <UiModal v-if="mergeOpen" :open="true" :label="customerLayout ? 'Merge customer' : t('contactsMergeTitle')"
      class="max-w-lg" @close="closeMerge"
    >
      <section data-testid="merge-panel" class="p-5 sm:p-6">
        <div class="flex items-start justify-between gap-3">
          <h2 id="merge-contact-heading" class="text-lg font-semibold">
            {{ customerLayout ? 'Merge customer' : t('contactsMergeTitle') }}
          </h2>
          <button
            type="button"
            class="text-sm text-muted-foreground underline-offset-2 hover:underline"
            data-testid="close-merge"
            @click="closeMerge"
          >
            {{ t('contactsMergeClose') }}
          </button>
        </div>

        <template v-if="mergeSource && !mergeResult">
          <p class="mt-2 text-sm text-muted-foreground">
            {{ t('contactsMergeIntro', { source: mergeSource.display_name }) }}
          </p>
          <Notice v-if="mergeError" kind="error" :message="mergeError" class="mt-3" />

          <p v-if="mergeLoading" class="mt-4 text-sm text-muted-foreground">
            {{ t('contactsMergeLoadingTargets') }}
          </p>
          <template v-else>
            <p v-if="!mergeTargetOptions.length" class="mt-4 text-sm text-muted-foreground">
              {{ t('contactsMergeNoTargets') }}
            </p>
            <div v-else class="mt-4">
              <label class="text-sm font-medium" for="merge-target">
                {{ t('contactsMergeTarget') }}
              </label>
              <UiContactCombo
                id="merge-target"
                v-model="mergeTargetId"
                data-testid="merge-target"
                class="mt-1 w-full rounded-md border border-border bg-card px-3 py-2"
                :options="comboOptions(mergeTargetOptions, (contact) => ({ value: contact.id, label: mergeTargetLabel(contact) }), { value: null, label: t('contactsMergeChooseTarget') })" placeholder="Search contacts…"
              />
            </div>
          </template>

          <div class="mt-5 flex flex-wrap gap-2">
            <button
              type="button"
              data-testid="confirm-merge"
              class="ui-button ui-button-danger"
              :disabled="mergeBusy || mergeLoading || mergeTargetId === null"
              @click="confirmMerge"
            >
              {{ t('contactsMergeConfirm') }}
            </button>
            <button
              type="button"
              data-testid="cancel-merge"
              class="ui-button ui-button-outline"
              @click="closeMerge"
            >
              {{ t('contactsCancel') }}
            </button>
          </div>
        </template>

        <div v-else-if="mergeResult" data-testid="merge-summary" class="mt-4">
          <p class="text-sm font-medium">
            {{ t('contactsMergeDone', { target: mergeResult.target.display_name }) }}
          </p>
          <p class="mt-1 text-sm text-muted-foreground">
            {{ t('contactsMergeMovedTotal', { count: movedTotal }) }}
          </p>
          <ul v-if="movedEntries.length" class="mt-3 space-y-1 text-sm">
            <li
              v-for="[table, count] in movedEntries"
              :key="table"
              class="flex items-center justify-between gap-4 rounded-md border border-border px-3 py-1.5"
            >
              <span>{{ referenceLabel(table) }}</span>
              <span class="font-mono tabular-nums">{{ count }}</span>
            </li>
          </ul>
          <p v-else class="mt-2 text-sm text-muted-foreground">
            {{ t('contactsMergeNoReferences') }}
          </p>
          <button
            type="button"
            data-testid="close-merge-summary"
            class="mt-5 inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground"
            @click="closeMerge"
          >
            {{ t('contactsMergeDoneButton') }}
          </button>
        </div>
      </section>
    </UiModal>
  </AppShell>
</template>
