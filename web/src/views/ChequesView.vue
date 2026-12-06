<script setup lang="ts">
import BankingActionsMenu from '@/components/BankingActionsMenu.vue'
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import { referenceListsApi, type ChequePayeeDefaults, formAccountOptions, type FormAccountOption, formReferenceOptions, formContactOptions, type FormContactOption } from '@/reference/api'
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
import {
  BankingApiError,
  bankingApi,
  type BankingApi,
  type ChequeDetail,
  type ChequeLine,
  type ChequeLineInput,
  type ChequeSummary,
  type ChequeWritePayload,
} from '@/banking/api'
import { contactsApi, type ContactRecord, type ContactsApi } from '@/contacts/api'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import { type ClassificationRow, type LocationRow, type ReferenceListsApi, type TaxCodeRow } from '@/reference/api'
import { purchaseDefaultTaxCodeId } from '@/documents/purchaseDocumentForm'
import { taxCentsFromPercent } from '@/documents/salesTax'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import AppShell from '@/components/AppShell.vue'
import UiContactCombo from '@/components/ui/UiContactCombo'
import PayeeBadges from '@/components/PayeeBadges.vue'
import PayeeDirectoryLinks from '@/components/PayeeDirectoryLinks.vue'
import { useCompanyFeatures } from '@/companies/features'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import { attachmentsApi } from '@/attachments/api'
import Notice from '@/components/Notice.vue'

const props = defineProps<{
  api?: BankingApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  contacts?: Pick<ContactsApi, 'listContacts'>
  taxCodesApi?: Pick<ReferenceListsApi, 'get'>
  locks?: EditLocksApi
}>()

const api = props.api ?? bankingApi
const directory = props.contacts ?? contactsApi
const lists = props.taxCodesApi ?? formReferenceOptions('cheques', () => route.params.id)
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
const isCreate = computed(() => route.name === 'cheques-create')
const isEdit = computed(() => route.name === 'cheques-edit')
const isShow = computed(() => route.name === 'cheques-show')
const isForm = computed(() => isCreate.value || isEdit.value)

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('documentUnexpectedError')
  },
})

interface LineDraft {
  key: number
  account_id: number | null
  contact_id: number | null
  newContactName: string
  description: string
  amount: string
  tax_code_id: number | null
  tax_overrides: Record<string, string>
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
    account_id: null,
    contact_id: null,
    newContactName: '',
    description: '',
    amount: '',
    tax_code_id: null,
    tax_overrides: {},
    secondary_tax_code_id: null,
    class_id: null,
    location_id: null,
    fund_id: null,
  }
}

const cheques = ref<ChequeSummary[]>([])
const current = ref<ChequeDetail | null>(null)
const accounts = ref<FormAccountOption[]>([])
const contacts = ref<FormContactOption[]>([])
const taxCodes = ref<TaxCodeRow[]>([])
const classes = ref<ClassificationRow[]>([])
const locations = ref<LocationRow[]>([])
const loading = ref(true)
const busy = ref(false)
const errorText = ref('')
const loadError = ref('')
const statusText = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)

const formBank = ref<number | null>(null)
const formNumber = ref('')
const duplicateNumber = ref(false)
let numberRequest = 0
const formDate = ref(todayDateString())
const formPayeeContact = ref<number | null>(null)
const formNewPayee = ref('')
const formPayeeName = ref('')
const payeeAddressOpen = ref(false)
const payeeDefaultsLoading = ref(false)
const payeeDefaultsError = ref('')
let payeeDefaultsRequest = 0
const formPayeeLine1 = ref('')
const formPayeeLine2 = ref('')
const formPayeeCity = ref('')
const formPayeeRegion = ref('')
const formPayeePostalCode = ref('')
const formPayeeCountry = ref('')
const formUpdatePayeeAddress = ref(false)
const formMemo = ref('')
const formLines = ref<LineDraft[]>([blankLine()])
const formError = ref('')
const pendingAttachments = ref<File[]>([])

const selectableAccounts = computed(() =>
  [...accounts.value].sort((a, b) =>
    a.code.localeCompare(b.code, undefined, { numeric: true }) || a.name.localeCompare(b.name)),
)
const bankAccounts = computed(() =>
  selectableAccounts.value.filter((account) => account.active && account.subtype === 'bank'),
)
const bankOptions = computed(() =>
  selectableAccounts.value.filter((account) =>
    account.subtype === 'bank' && (account.active || account.id === formBank.value)),
)
const selectedPayee = computed(() => contacts.value.find((contact) => contact.id === formPayeeContact.value))

function describe(err: unknown): string {
  if (err instanceof BankingApiError) {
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
    case 'voided':
      return t('documentStatusVoided')
    default:
      return status
  }
}

function statusTone(status: string): 'neutral' | 'positive' | 'warning' {
  if (status === 'draft') return 'warning'
  return status === 'posted' ? 'positive' : 'neutral'
}

function accountLabel(id: number | null): string {
  const account = accounts.value.find((row) => row.id === id)
  return account ? `${account.code} — ${account.name}` : '—'
}

function accountSubtype(id: number | null): string {
  return accounts.value.find((row) => row.id === id)?.subtype ?? ''
}

function lineContactRole(line: LineDraft): 'customer' | 'vendor' | null {
  switch (accountSubtype(line.account_id)) {
    case 'accounts_receivable':
      return 'customer'
    case 'accounts_payable':
      return 'vendor'
    default:
      return null
  }
}

function selectLineAccount(line: LineDraft): void {
  const role = lineContactRole(line)
  if (role) {
    if (!line.contact_id && contactOptions(role).some((contact) => contact.id === formPayeeContact.value)) {
      line.contact_id = formPayeeContact.value
    }
    line.tax_code_id = null
    line.secondary_tax_code_id = null
    line.tax_overrides = {}
    return
  }
  line.contact_id = null
  line.newContactName = ''
  if (!line.tax_code_id) {
    const account = accounts.value.find((row) => row.id === line.account_id)
    line.tax_code_id = purchaseDefaultTaxCodeId(account?.default_tax_code_id, taxCodes.value)
  }
}

function contactOptions(role: 'customer' | 'vendor' | null): FormContactOption[] {
  if (role === 'customer') {
    return contacts.value.filter((contact) => contact.is_customer)
  }
  if (role === 'vendor') {
    return contacts.value.filter((contact) => contact.is_vendor)
  }
  return contacts.value
}

function codeRate(id: number | null): string {
  return id ? taxCodes.value.find((code) => code.id === id)?.rate ?? '' : ''
}

function lineAmounts(line: LineDraft): { amount: number; tax: number; total: number; valid: boolean } {
  const amount = parseDecimalToCents(line.amount)
  if (amount === null || amount < 0) {
    return { amount: 0, tax: 0, total: 0, valid: false }
  }
  const primary = line.tax_code_id
    ? overrideCents(line, line.tax_code_id) ?? taxCentsFromPercent(amount, codeRate(line.tax_code_id))
    : 0
  const secondary = line.secondary_tax_code_id
    ? overrideCents(line, line.secondary_tax_code_id) ?? taxCentsFromPercent(amount, codeRate(line.secondary_tax_code_id))
    : 0
  if (primary === null || secondary === null) {
    return { amount, tax: 0, total: amount, valid: false }
  }
  return { amount, tax: primary + secondary, total: amount + primary + secondary, valid: true }
}

const formTotal = computed(() =>
  formLines.value.reduce((sum, line) => sum + lineAmounts(line).total, 0),
)

async function loadDirectory(): Promise<void> {
  const [accountList, contactList, taxList, classList, locationList] = await Promise.all([
    (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'cheques', route.params.id)),
    loadContacts(),
    lists.get<TaxCodeRow>(slug.value, 'tax-codes'),
    lists.get<ClassificationRow>(slug.value, 'classifications'),
    lists.get<LocationRow>(slug.value, 'locations'),
  ])
  accounts.value = accountList
  contacts.value = contactList
  taxCodes.value = taxList.items.filter((code) =>
    !props.taxCodesApi || (code.is_active && (code.applies_to === '' || code.applies_to === 'both' || code.applies_to === 'purchase_only')))
  classes.value = classList.items.filter((row) => !props.taxCodesApi || row.is_active)
  locations.value = locationList.items.filter((row) => !props.taxCodesApi || row.is_active)
}

async function loadContacts(): Promise<FormContactOption[]> {
  if (!props.contacts) return formContactOptions(slug.value, 'cheques', route.params.id)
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

async function refreshList(): Promise<void> {
  await perform(async () => {
    const page = await api.listCheques(slug.value, { search: search.value, page: listPage.value, per_page: 25 })
    cheques.value = page.items
    listMeta.value = page.meta ?? null
  })
}

function applyChequeSearch(): void {
  listPage.value = 1
  void router.replace({ query: { ...(search.value.trim() ? { q: search.value.trim() } : {}), ...(listPage.value > 1 ? { page: String(listPage.value) } : {}) } })
  void refreshList()
}

function changeChequePage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: { ...(search.value.trim() ? { q: search.value.trim() } : {}), ...(listPage.value > 1 ? { page: String(listPage.value) } : {}) } })
  void refreshList()
}

async function loadRoute(): Promise<void> {
  payeeAddressOpen.value = false
  payeeDefaultsRequest += 1
  payeeDefaultsLoading.value = false
  payeeDefaultsError.value = ''
  loading.value = true
  errorText.value = ''
  statusText.value = ''
  loadError.value = ''
  formError.value = ''
  await lock.release()
  current.value = null
  if (isCreate.value) {
    try {
      await loadDirectory()
      resetForm()
      const from = Number(route.query.from)
      if (Number.isSafeInteger(from) && from > 0) {
        try {
          populateForm(await api.getCheque(slug.value, from))
          formDate.value = todayDateString()
          formNumber.value = ''
        } catch (err) {
          if (!(err instanceof BankingApiError) || err.status !== 404) throw err
        }
      }
      await checkChequeNumber(true)
    } catch (err) {
      loadError.value = describe(err)
    }
    loading.value = false
    return
  }
  if (isEdit.value || isShow.value) {
    if (!routeID.value) {
      loadError.value = t('chequesLoadFailed')
      loading.value = false
      return
    }
    try {
      await loadDirectory()
      const detail = await api.getCheque(slug.value, routeID.value)
      current.value = detail
      if (isEdit.value) {
        if (detail.status === 'voided') {
          errorText.value = t('chequesActionFailed')
        } else {
          populateForm(detail)
          await checkChequeNumber()
          await lock.begin(slug.value, 'cheques', detail.record_id)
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

async function checkChequeNumber(suggest = false): Promise<void> {
  const request = ++numberRequest
  const bank = formBank.value
  const number = formNumber.value
  duplicateNumber.value = false
  if (!bank) {
    if (suggest) formNumber.value = '1001'
    return
  }
  if (!suggest && number.trim() === '') return
  try {
    const options = await api.getChequeNumber(slug.value, bank, number, isEdit.value ? routeID.value : undefined, suggest)
    if (request !== numberRequest || formBank.value !== bank || formNumber.value !== number) return
    if (suggest && options.next_cheque_no) {
      formNumber.value = options.next_cheque_no
    } else {
      duplicateNumber.value = options.duplicate
    }
  } catch (err) {
    if (request === numberRequest) errorText.value = describe(err)
  }
}

async function uploadPendingChequeAttachments(id: number): Promise<void> {
  if (!pendingAttachments.value.length) {
    return
  }
  await attachmentsApi.upload(slug.value, 'cheque', id, pendingAttachments.value, () => {})
  pendingAttachments.value = []
}

function choosePendingChequeAttachments(event: Event): void {
  pendingAttachments.value = Array.from((event.target as HTMLInputElement).files ?? [])
}

function resetForm(): void {
  formBank.value = bankAccounts.value.find((account) => account.active)?.id ?? null
  formNumber.value = ''
  formDate.value = todayDateString()
  formPayeeContact.value = null
  formNewPayee.value = ''
  formPayeeName.value = ''
  formPayeeLine1.value = ''
  formPayeeLine2.value = ''
  formPayeeCity.value = ''
  formPayeeRegion.value = ''
  formPayeePostalCode.value = ''
  formPayeeCountry.value = ''
  formUpdatePayeeAddress.value = false
  formMemo.value = ''
  formLines.value = [blankLine()]
  formError.value = ''
  pendingAttachments.value = []
}

function lineToDraft(line: ChequeLine): LineDraft {
  nextLineKey += 1
  return {
    key: nextLineKey,
    account_id: line.account_id || null,
    contact_id: line.contact_id || null,
    newContactName: '',
    description: line.description,
    amount: centsToDecimalString(line.amount_cents),
    tax_code_id: line.tax_code_id || null,
    tax_overrides: chequeOverrides(line),
    secondary_tax_code_id: line.secondary_tax_code_id || null,
    class_id: line.class_id || null,
    location_id: line.location_id || null,
    fund_id: line.fund_id || null,
  }
}

function populateForm(detail: ChequeDetail): void {
  formBank.value = detail.bank_account_id || null
  formNumber.value = detail.cheque_no
  formDate.value = detail.cheque_date
  formPayeeContact.value = detail.payee_contact_id || null
  formNewPayee.value = ''
  formPayeeName.value = detail.payee_name
  formPayeeLine1.value = detail.payee_line1 ?? ''
  formPayeeLine2.value = detail.payee_line2 ?? ''
  formPayeeCity.value = detail.payee_city ?? ''
  formPayeeRegion.value = detail.payee_region ?? ''
  formPayeePostalCode.value = detail.payee_postal_code ?? ''
  formPayeeCountry.value = detail.payee_country ?? ''
  formUpdatePayeeAddress.value = false
  formMemo.value = detail.memo
  formLines.value = detail.lines.length ? detail.lines.map(lineToDraft) : [blankLine()]
  formError.value = ''
}

async function choosePayee(): Promise<void> {
  formUpdatePayeeAddress.value = false
  const contact = selectedPayee.value
  formPayeeName.value = contact?.display_name ?? ''
  const request = ++payeeDefaultsRequest
  payeeDefaultsLoading.value = true
  payeeDefaultsError.value = ''
  let defaults: ChequePayeeDefaults | undefined
  try {
    defaults = contact && (props.contacts ? contact as ChequePayeeDefaults : await referenceListsApi.chequePayee(slug.value, contact.id))
  } catch (err) {
    if (request === payeeDefaultsRequest) payeeDefaultsError.value = describe(err)
    return
  } finally {
    if (request === payeeDefaultsRequest) payeeDefaultsLoading.value = false
  }
  if (request !== payeeDefaultsRequest || contact?.id !== selectedPayee.value?.id) return
  if (!formMemo.value && defaults?.account_no) formMemo.value = defaults.account_no
  formPayeeLine1.value = defaults?.billing_line1 ?? ''
  formPayeeLine2.value = defaults?.billing_line2 ?? ''
  formPayeeCity.value = defaults?.billing_city ?? ''
  formPayeeRegion.value = defaults?.billing_region ?? ''
  formPayeePostalCode.value = defaults?.billing_postal_code ?? ''
  formPayeeCountry.value = defaults?.billing_country ?? ''
  for (const line of formLines.value) {
    const role = lineContactRole(line)
    if (!line.contact_id && !line.newContactName && contact &&
        ((role === 'customer' && contact.is_customer) || (role === 'vendor' && contact.is_vendor))) {
      line.contact_id = contact.id
    }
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

function chequeOverrides(line: ChequeLine): Record<string, string> {
  const out: Record<string, string> = {}
  if (line.tax_code_id && typeof line.tax_override_cents === 'number') {
    out[String(line.tax_code_id)] = centsToDecimalString(line.tax_override_cents)
  }
  if (line.secondary_tax_code_id && typeof line.secondary_tax_override_cents === 'number') {
    out[String(line.secondary_tax_code_id)] = centsToDecimalString(line.secondary_tax_override_cents)
  }
  return out
}

function overrideCents(line: LineDraft, code: number): number | null | undefined {
  const raw = line.tax_overrides[String(code)]
  if (raw === undefined || raw.trim() === '') {
    return null
  }
  return parseDecimalToCents(raw)
}

function buildPayload(post: boolean): ChequeWritePayload | null {
  formError.value = ''
  if (!formBank.value) {
    formError.value = t('chequesRequiredBank')
    return null
  }
  if (!formNumber.value.trim()) {
    formError.value = t('chequesRequiredNumber')
    return null
  }
  if (!/^\d{4}-\d{2}-\d{2}$/.test(formDate.value.trim())) {
    formError.value = t('chequesRequiredDate')
    return null
  }
  if (!formPayeeName.value.trim() && !formNewPayee.value.trim()) {
    formError.value = t('chequesRequiredPayee')
    return null
  }
  const lines: ChequeLineInput[] = []
  for (const line of formLines.value) {
    if (!line.account_id) {
      formError.value = t('chequesRequiredLines')
      return null
    }
    const amount = parseDecimalToCents(line.amount)
    if (amount === null || amount < 0) {
      formError.value = t('chequesInvalidAmount')
      return null
    }
    const role = lineContactRole(line)
    if (role && !line.contact_id && !line.newContactName.trim()) {
      formError.value = t('chequesRequiredLines')
      return null
    }
    const row: ChequeLineInput = {
      account_id: line.account_id,
      description: line.description.trim(),
      amount_cents: amount,
    }
    if (line.contact_id) {
      row.contact_id = line.contact_id
    }
    if (role && line.newContactName.trim()) {
      row.new_contact_name = line.newContactName
    }
    if (line.tax_code_id) {
      row.tax_code_id = line.tax_code_id
      const override = overrideCents(line, line.tax_code_id)
      if (override === undefined) {
        formError.value = t('chequesInvalidTaxOverride')
        return null
      }
      if (override !== null) row.tax_override_cents = override
    }
    if (line.secondary_tax_code_id) {
      row.secondary_tax_code_id = line.secondary_tax_code_id
      const override = overrideCents(line, line.secondary_tax_code_id)
      if (override === undefined) {
        formError.value = t('chequesInvalidTaxOverride')
        return null
      }
      if (override !== null) row.secondary_tax_override_cents = override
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
    lines.push(row)
  }
  const payload: ChequeWritePayload = {
    bank_account_id: formBank.value,
    cheque_no: formNumber.value.trim(),
    cheque_date: formDate.value.trim(),
    payee_name: formPayeeName.value.trim(),
    ...(formNewPayee.value.trim() ? { new_payee_name: formNewPayee.value.trim() } : {}),
    payee_address: {
      line1: formPayeeLine1.value,
      line2: formPayeeLine2.value,
      city: formPayeeCity.value,
      region: formPayeeRegion.value,
      postal_code: formPayeePostalCode.value,
      country: formPayeeCountry.value,
    },
    memo: formMemo.value.trim(),
    lines,
  }
  if (formPayeeContact.value) {
    payload.payee_contact_id = formPayeeContact.value
    if (formUpdatePayeeAddress.value) payload.update_payee_address = true
  }
  if (post) {
    payload.post = true
  }
  return payload
}

async function save(post: boolean): Promise<void> {
  if (loading.value || loadError.value || payeeDefaultsLoading.value || payeeDefaultsError.value) return
  if (busy.value || lock.blocked.value) {
    return
  }
  const payload = isEdit.value && current.value ? buildPayload(false) : buildPayload(post)
  if (!payload) {
    return
  }
  const editing = current.value
  await perform(async () => {
    const saved = isEdit.value && editing
      ? await api.updateCheque(slug.value, editing.id, payload, lock.credentials.value)
      : await api.createCheque(slug.value, payload)
    if (!editing) {
      await uploadPendingChequeAttachments(saved.id)
    }
    statusText.value = t(isEdit.value ? 'chequesUpdated' : 'chequesDraftSaved', { no: saved.cheque_no })
    await router.push({ name: 'cheques-show', params: { company: slug.value, id: saved.id } })
  })
}

function withActionLease(recordId: string | undefined, run: () => Promise<void>): Promise<void> {
  return (async () => {
    if (recordId) {
      const claimed = await lock.begin(slug.value, 'cheques', recordId)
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
  })()
}

async function runAction(action: 'post' | 'void' | 'delete'): Promise<void> {
  const cheque = current.value
  if (!cheque) {
    return
  }
  if (action === 'void' && !window.confirm(t('chequesConfirmVoid', { no: cheque.cheque_no }))) {
    return
  }
  if (action === 'delete' && !window.confirm(t('chequesConfirmDelete', { no: cheque.cheque_no }))) {
    return
  }
  await withActionLease(cheque.record_id, async () => {
    await perform(async () => {
      if (action === 'delete') {
        await api.deleteCheque(slug.value, cheque.id, lock.credentials.value)
        await router.push({ name: 'cheques', params: { company: slug.value } })
        return
      }
      const saved = await api.runChequeAction(slug.value, cheque.id, action, lock.credentials.value)
      current.value = saved
      statusText.value = t(action === 'post' ? 'chequesPosted' : 'chequesVoided', { no: saved.cheque_no })
    })
  })
}
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <RouterLink v-if="!isForm && !isShow" :to="{ name: 'banking', params: { company: slug } }" class="text-sm text-primary hover:underline">
          {{ t('bankingLink') }}
        </RouterLink>
        <RouterLink v-else :to="{ name: 'cheques', params: { company: slug } }" class="text-sm text-muted-foreground hover:underline">← Checks</RouterLink>
        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          {{ isCreate ? t('chequesCreateHeading') : isEdit ? t('chequesEditHeading') : isShow ? (current ? 'Check #' + current.cheque_no : t('chequesTitle')) : t('chequesTitle') }}
        </h1>
        <p v-if="!isForm && !isShow" class="text-sm text-muted-foreground">{{ t('chequesIntro') }}</p>
      </div>
      <RouterLink
        v-if="!isForm && !isShow"
        :to="{ name: 'cheques-create', params: { company: slug } }"
        class="ui-button ui-button-primary"
        data-testid="new-cheque"
      >
        <UiIcon name="plus" class="size-4" />
        {{ t('chequesNew') }}
      </RouterLink>
    </div>

    <Notice v-if="loadError" kind="error" :message="loadError" class="mt-4" />
    <Notice v-if="errorText" kind="error" :message="errorText" class="mt-4" />
    <Notice v-if="statusText" kind="status" :message="statusText" class="mt-4" />
    <p v-if="loading" class="mt-5 text-sm text-muted-foreground" role="status">{{ t('chequesLoading') }}</p>

    <section v-else-if="!isForm && !isShow" class="mt-5">
      <form class="mt-4 flex flex-col gap-3 sm:flex-row" @submit.prevent="applyChequeSearch">
        <input v-model="search" type="search" :placeholder="t('chequesSearch')" class="ui-field px-3 py-2 text-sm sm:max-w-md" data-testid="cheque-search">
        <button type="submit" class="ui-button ui-button-outline">Search</button>
      </form>

      <p v-if="cheques.length === 0" class="mt-6 text-sm text-muted-foreground">{{ t('chequesEmpty') }}</p>
      <div v-if="cheques.length" class="mt-4 space-y-3 lg:hidden">
        <RouterLink
          v-for="cheque in cheques"
          :key="`${cheque.type ?? 'expense'}-${cheque.id}`"
          :to="cheque.type === 'payroll'
            ? { name: 'pay-runs-show', params: { company: slug, id: String(cheque.pay_run_id ?? 0) } }
            : { name: 'cheques-show', params: { company: slug, id: cheque.id } }"
          class="ui-card block p-4 hover:bg-muted"
        >
          <div class="flex items-start justify-between gap-3">
            <span class="min-w-0 truncate font-mono font-semibold" :title="cheque.cheque_no">{{ cheque.cheque_no }}</span>
            <UiBadge :tone="statusTone(cheque.status)">{{ statusLabel(cheque.status) }}</UiBadge>
          </div>
          <p class="mt-1 text-sm wrap-anywhere">{{ cheque.payee_name }}</p>
          <p class="mt-1 text-sm text-muted-foreground wrap-anywhere">{{ cheque.bank_account_name }}</p>
          <div class="mt-3 flex flex-wrap items-end justify-between gap-2">
            <span class="text-xs text-muted-foreground">{{ cheque.cheque_date }}</span>
            <span class="font-mono font-semibold tabular-nums">{{ formatCents(cheque.amount_cents) }}</span>
          </div>
        </RouterLink>
      </div>
      <div v-if="cheques.length" class="ui-card mt-4 hidden min-w-0 overflow-x-auto lg:block">
        <table class="ui-table" data-testid="cheque-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('chequesColDate') }}</th>
              <th class="px-4 py-2 text-left">{{ t('chequesColNumber') }}</th>
              <th class="px-4 py-2 text-left">{{ t('chequesColPayee') }}</th>
              <th v-if="companyFeatures.enabled('features_payroll')" class="px-4 py-2 text-left">{{ t('chequesColPayRun') }}</th>
              <th class="px-4 py-2 text-left">{{ t('chequesColBank') }}</th>
              <th class="px-4 py-2 text-right">{{ t('chequesColAmount') }}</th>
              <th class="px-4 py-2 text-left">{{ t('chequesColStatus') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="cheque in cheques" :key="`${cheque.type ?? 'expense'}-${cheque.id}`" :data-testid="cheque.type === 'payroll' ? `payroll-cheque-row-${cheque.id}` : `cheque-row-${cheque.id}`">
              <td class="px-4 py-2 whitespace-nowrap">{{ cheque.cheque_date }}</td>
              <td class="px-4 py-2 font-mono wrap-anywhere">
                <RouterLink v-if="cheque.type === 'payroll'" :to="{ name: 'pay-runs-show', params: { company: slug, id: String(cheque.pay_run_id ?? 0) } }" class="inline-block max-w-40 truncate align-bottom underline" :title="cheque.cheque_no">{{ cheque.cheque_no }}</RouterLink>
                <RouterLink v-else :to="{ name: 'cheques-show', params: { company: slug, id: cheque.id } }" class="inline-block max-w-40 truncate align-bottom underline" :title="cheque.cheque_no">{{ cheque.cheque_no }}</RouterLink>
                <RouterLink v-if="cheque.type !== 'payroll'" :to="{ name: 'cheques-create', params: { company: slug }, query: { from: cheque.id } }" class="ml-2 underline">
                  Duplicate
                </RouterLink>
                <span v-if="cheque.type === 'payroll'" class="ml-2 rounded-full bg-muted px-2 py-0.5 text-xs">{{ t('chequesPayrollBadge') }}</span>
              </td>
              <td class="px-4 py-2 wrap-anywhere">{{ cheque.payee_name }}</td>
              <td v-if="companyFeatures.enabled('features_payroll')" class="px-4 py-2 text-muted-foreground wrap-anywhere">
                <RouterLink v-if="cheque.pay_run_id" :to="{ name: 'pay-runs-show', params: { company: slug, id: String(cheque.pay_run_id) } }" class="underline whitespace-nowrap">{{ cheque.pay_run_no }}</RouterLink>
              </td>
              <td class="px-4 py-2 text-muted-foreground wrap-anywhere">{{ cheque.bank_account_name }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(cheque.amount_cents) }}</td>
              <td class="px-4 py-2 wrap-anywhere">
                <UiBadge :tone="statusTone(cheque.status)" :data-testid="`cheque-status-${cheque.id}`">{{ statusLabel(cheque.status) }}</UiBadge>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="cheque-pagination">
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page <= 1 || busy" data-testid="cheque-previous" @click="changeChequePage(listMeta.page - 1)">{{ t('chequesPrevious') }}</button>
        <span class="text-muted-foreground">{{ t('chequesPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page >= listMeta.total_pages || busy" data-testid="cheque-next" @click="changeChequePage(listMeta.page + 1)">{{ t('chequesNext') }}</button>
      </div>
    </section>

    <section v-else-if="isForm" class="mt-5">
      <Notice v-if="payeeDefaultsError" kind="error" :message="payeeDefaultsError" />
        <Notice v-if="formError" kind="error" :message="formError" class="mb-3" />
      <Notice v-if="lock.message.value" kind="error" :message="lock.message.value" class="mb-3" />
      <Notice v-if="lock.state.value === 'held' && lock.noun.value" kind="status" :message="t('editLockEditing', { noun: lock.noun.value })" class="mb-3" />
      <form class="space-y-5" data-testid="cheque-form" @submit.prevent="save(false)">
        <fieldset :disabled="busy || lock.blocked.value" class="space-y-5">
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="block text-sm">
              <span class="font-medium">{{ t('chequesBankAccount') }}</span>
              <select v-model="formBank" class="ui-field mt-1 px-3 py-2" data-testid="cheque-bank" @change="checkChequeNumber(isCreate)">
                <option :value="null">{{ t('chequesBankPlaceholder') }}</option>
                <option v-for="account in bankOptions" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option>
              </select>
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('chequesNumber') }}</span>
              <input v-model="formNumber" class="ui-field mt-1 px-3 py-2" data-testid="cheque-number" @input="duplicateNumber = false" @blur="checkChequeNumber()">
              <span v-if="duplicateNumber" class="mt-1 block text-sm text-amber-700 dark:text-amber-300" data-testid="duplicate-cheque-warning">
                Already used on this account. Fine for DD / EFT / e-transfer. Check it if this is a paper check.
              </span>
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('chequesDate') }}</span>
              <input v-model="formDate" type="date" class="ui-field mt-1 px-3 py-2" data-testid="cheque-date">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('chequesMemo') }}</span>
              <input v-model="formMemo" class="ui-field mt-1 px-3 py-2" data-testid="cheque-memo">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('chequesPayee') }}</span>
              <UiContactCombo
                v-model="formPayeeContact"
                v-model:new-name="formNewPayee"
                :options="contacts.filter((contact) => contact.is_customer || contact.is_vendor || contact.is_employee || contact.is_other_name)
                  .map((contact) => ({ value: contact.id, label: contact.display_name }))"
                :placeholder="t('chequesPayeePlaceholder')"
                :aria-label="t('chequesPayee')"
                data-testid="cheque-payee"
                create-label="other name"
                new-name-testid="cheque-new-payee"
                clearable
                @change="choosePayee"
              />
              <PayeeBadges :payee="selectedPayee" />
            </label>
            <PayeeDirectoryLinks v-if="formNewPayee.trim()" :company="slug" :name="formNewPayee" />
            <label class="block text-sm">
              <span class="font-medium">{{ t('chequesPayeeName') }}</span>
              <input v-model="formPayeeName" :placeholder="t('chequesPayeeNamePlaceholder')" class="ui-field mt-1 px-3 py-2" data-testid="cheque-payee-name">
            </label>
          </div>

          <div class="ui-card p-4">
            <div class="flex items-start justify-between gap-3">
              <div>
                <h2 class="text-sm font-medium">Address</h2>
                <p class="mt-1 text-sm text-muted-foreground" data-testid="cheque-address-summary">
                  {{ [formPayeeLine1, formPayeeLine2, formPayeeCity, formPayeeRegion, formPayeePostalCode, formPayeeCountry].filter(Boolean).join(', ') || 'No address' }}
                </p>
              </div>
              <button
                type="button"
                class="ui-button ui-button-ghost ui-button-sm"
                aria-controls="cheque-payee-address"
                :aria-expanded="payeeAddressOpen"
                data-testid="cheque-address-toggle"
                @click="payeeAddressOpen = !payeeAddressOpen"
              >{{ payeeAddressOpen ? 'Hide' : 'Show' }}</button>
            </div>
            <fieldset v-show="payeeAddressOpen" id="cheque-payee-address" class="mt-4 grid gap-3 sm:grid-cols-2">
              <label class="block text-xs">
                <span>{{ t('chequesAddressLine1') }}</span>
                <input v-model="formPayeeLine1" :disabled="payeeDefaultsLoading" class="ui-field mt-1 px-2 py-1.5" data-testid="cheque-payee-line1">
              </label>
              <label class="block text-xs">
                <span>{{ t('chequesAddressLine2') }}</span>
                <input v-model="formPayeeLine2" :disabled="payeeDefaultsLoading" class="ui-field mt-1 px-2 py-1.5" data-testid="cheque-payee-line2">
              </label>
              <label class="block text-xs">
                <span>{{ t('chequesAddressCity') }}</span>
                <input v-model="formPayeeCity" :disabled="payeeDefaultsLoading" class="ui-field mt-1 px-2 py-1.5" data-testid="cheque-payee-city">
              </label>
              <label class="block text-xs">
                <span>{{ t('chequesAddressRegion') }}</span>
                <input v-model="formPayeeRegion" :disabled="payeeDefaultsLoading" class="ui-field mt-1 px-2 py-1.5" data-testid="cheque-payee-region">
              </label>
              <label class="block text-xs">
                <span>{{ t('chequesAddressPostal') }}</span>
                <input v-model="formPayeePostalCode" :disabled="payeeDefaultsLoading" class="ui-field mt-1 px-2 py-1.5" data-testid="cheque-payee-postal">
              </label>
              <label class="block text-xs">
                <span>{{ t('chequesAddressCountry') }}</span>
                <input v-model="formPayeeCountry" :disabled="payeeDefaultsLoading" maxlength="2" class="ui-field mt-1 px-2 py-1.5" data-testid="cheque-payee-country">
              </label>
              <label v-if="formPayeeContact && !formNewPayee.trim()" class="flex items-center gap-2 text-sm sm:col-span-3">
                <input v-model="formUpdatePayeeAddress" type="checkbox">
                Save this address to the payee’s contact
              </label>
            </fieldset>
          </div>

          <div class="space-y-3">
            <div class="flex items-center justify-between">
              <h2 class="text-lg font-semibold">{{ t('chequesLinesHeading') }}</h2>
              <button type="button" class="ui-button ui-button-outline ui-button-sm" data-testid="cheque-add-line" @click="addLine">{{ t('chequesAddLine') }}</button>
            </div>
            <div v-for="(line, index) in formLines" :key="line.key" class="ui-card p-3">
              <div class="grid gap-3 sm:grid-cols-[minmax(0,1.25fr)_minmax(0,1.6fr)_6rem_8rem]">
                <label class="block text-xs min-w-0">
                  <span>{{ t('chequesLineAccount') }}</span>
                  <UiAccountCombo
                    v-model="line.account_id"
                    :options="selectableAccounts.map((account) => ({ value: account.id, label: `${account.code} — ${account.name}` }))"
                    :placeholder="t('chequesLineAccountPlaceholder')"
                    :aria-label="t('chequesLineAccountPlaceholder')"
                    :data-testid="index === 0 ? 'cheque-line-account' : undefined"
                    clearable
                    @change="selectLineAccount(line)"
                  />
                </label>
                <label class="block text-xs min-w-0">
                  <span>{{ t('chequesLineDescription') }}</span>
                  <input v-model="line.description" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'cheque-line-description' : undefined">
                </label>
                <label class="block text-xs">
                  <span>{{ t('chequesLineAmount') }}</span>
                  <input v-model="line.amount" inputmode="decimal" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'cheque-line-amount' : undefined">
                </label>
                <label class="block text-xs">
                  <span>{{ t('chequesLineTax') }}</span>
                  <select v-model="line.tax_code_id" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'cheque-line-tax' : undefined">
                    <option :value="null">{{ t('chequesLineTaxNone') }}</option>
                    <option v-for="code in taxCodes" :key="code.id" :value="code.id">{{ code.code }} {{ code.rate }}%</option>
                  </select>
                </label>
                <label v-if="lineContactRole(line)" class="block text-xs sm:col-span-2">
                  <span>{{ t('chequesLineContact') }}</span>
                  <UiContactCombo
                    v-model="line.contact_id"
                    v-model:new-name="line.newContactName"
                    :options="contactOptions(lineContactRole(line)).map((contact) => ({ value: contact.id, label: contact.display_name }))"
                    :create-label="lineContactRole(line) ?? undefined"
                    :placeholder="t('chequesLineContactPlaceholder')"
                    :aria-label="t('chequesLineContact')"
                    :data-testid="index === 0 ? 'cheque-line-contact' : undefined"
                    :new-name-testid="index === 0 ? 'cheque-line-new-contact' : undefined"
                    clearable
                  />
                </label>
                <label v-if="line.tax_code_id" class="block text-xs">
                  <span>{{ t('chequesLineTaxOverride') }}</span>
                  <input v-model="line.tax_overrides[String(line.tax_code_id)]" inputmode="decimal" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'cheque-line-tax-override' : undefined">
                </label>
                <label class="block text-xs">
                  <span>{{ t('documentLineSecondTax') }}</span>
                  <select v-model="line.secondary_tax_code_id" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'cheque-line-secondary-tax' : undefined">
                    <option :value="null">{{ t('chequesLineTaxNone') }}</option>
                    <option v-for="code in taxCodes" :key="code.id" :value="code.id">{{ code.code }} {{ code.rate }}%</option>
                  </select>
                </label>
                <label v-if="line.secondary_tax_code_id" class="block text-xs">
                  <span>{{ t('chequesLineTaxOverride') }}</span>
                  <input v-model="line.tax_overrides[String(line.secondary_tax_code_id)]" inputmode="decimal" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'cheque-line-secondary-tax-override' : undefined">
                </label>
                <label v-if="companyFeatures.enabled('features_classes')" class="block text-xs">
                  <span>{{ t('documentLineClass') }}</span>
                  <select v-model="line.class_id" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'cheque-line-class' : undefined">
                    <option :value="null">{{ t('documentLineNone') }}</option>
                    <option v-for="option in classes" :key="option.id" :value="option.id">{{ option.name }}</option>
                  </select>
                </label>
                <label v-if="companyFeatures.enabled('features_locations')" class="block text-xs">
                  <span>{{ t('documentLineLocation') }}</span>
                  <select v-model="line.location_id" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'cheque-line-location' : undefined">
                    <option :value="null">{{ t('documentLineNone') }}</option>
                    <option v-for="option in locations" :key="option.id" :value="option.id">{{ option.name }}</option>
                  </select>
                </label>
                <div class="flex items-end justify-between gap-2 text-xs sm:col-span-2">
                  <span class="text-muted-foreground">{{ t('chequesLineAmount') }}: <span class="font-mono">{{ formatCents(lineAmounts(line).total) }}</span></span>
                  <button type="button" class="ui-button ui-button-outline ui-button-sm" @click="removeLine(index)">{{ t('chequesRemoveLine') }}</button>
                </div>
              </div>
            </div>
          </div>

          <AttachmentsPanel
            v-if="isEdit && current"
            :slug="slug"
            document-type="cheque"
            :document-id="current.id"
          />
          <div v-else class="ui-card p-4">
            <label class="text-sm font-medium" for="cheque-new-attachments">{{ t('chequesAttachments') }}</label>
            <input
              id="cheque-new-attachments"
              type="file"
              multiple
              accept=".pdf,image/*,.doc,.docx,.xls,.xlsx"
              class="mt-2 block w-full text-sm"
              @change="choosePendingChequeAttachments"
            />
            <p v-if="pendingAttachments.length" class="mt-2 text-sm text-muted-foreground">
              {{ t('billsAttachmentsQueued', { count: pendingAttachments.length }) }}
            </p>
          </div>

          <div class="flex justify-end text-sm font-semibold">
            {{ t('chequesTotal') }}: <span class="ml-2 font-mono" data-testid="cheque-total">{{ formatCents(formTotal) }}</span>
          </div>

          <div class="flex flex-wrap gap-3">
            <button type="submit" class="ui-button ui-button-primary" data-testid="cheque-save">
              {{ isEdit ? t('chequesSave') : t('chequesSaveDraft') }}
            </button>
            <button v-if="!isEdit" type="button" class="ui-button ui-button-outline" data-testid="cheque-save-post" @click="save(true)">
              {{ t('chequesSaveAndPost') }}
            </button>
            <RouterLink :to="{ name: isEdit && current ? 'cheques-show' : 'cheques', params: isEdit && current ? { company: slug, id: current.id } : { company: slug } }" class="ui-button ui-button-outline">
              {{ t('chequesCancel') }}
            </RouterLink>
          </div>
        </fieldset>
      </form>
    </section>

    <section v-else-if="current" class="mt-5" data-testid="cheque-show">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="min-w-0">
          <p class="text-sm text-muted-foreground">{{ current.payee_name }} · {{ current.cheque_date }} · {{ current.bank_account_name }}</p>
          <p v-if="current.payee_line1 || current.payee_city" class="mt-1 text-sm text-muted-foreground">
            {{ [current.payee_line1, current.payee_line2, current.payee_city, current.payee_region, current.payee_postal_code, current.payee_country].filter(Boolean).join(', ') }}
          </p>
          <div class="mt-2 flex items-center gap-2">
            <UiBadge :tone="statusTone(current.status)" data-testid="cheque-show-status">{{ statusLabel(current.status) }}</UiBadge>
            <span v-if="current.journal_entry_id" class="text-sm text-muted-foreground">{{ t('chequesJournalEntry') }} #{{ current.journal_entry_id }}</span>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <RouterLink
            v-if="current.status !== 'voided'"
            :to="{ name: 'cheques-edit', params: { company: slug, id: current.id } }"
            class="ui-button ui-button-primary"
            data-testid="cheque-edit"
          >{{ t('chequesEdit') }}</RouterLink>
          <button v-if="current.status === 'draft'" type="button" class="ui-button ui-button-outline" data-testid="cheque-post" @click="runAction('post')">{{ t('chequesPost') }}</button>
          <BankingActionsMenu label="Actions" data-testid="cheque-actions-menu">
            <DocumentPrintButton :company="slug" :path="`cheques/${current.id}/print`" :label="t('chequesPrint')" class="w-full [&>button]:w-full [&>button]:justify-start [&>button]:border-0 [&>button]:text-sm" @click.stop />
            <RouterLink :to="{ name: 'cheques-create', params: { company: slug }, query: { from: current.id } }" class="ui-menu-item">Duplicate</RouterLink>
            <button v-if="current.status === 'posted'" type="button" class="ui-menu-item text-destructive" data-testid="cheque-void" @click="runAction('void')">{{ t('chequesVoid') }}</button>
            <button v-if="current.status === 'draft'" type="button" class="ui-menu-item text-destructive" data-testid="cheque-delete" @click="runAction('delete')">{{ t('chequesDelete') }}</button>
          </BankingActionsMenu>
        </div>
      </div>
      <p v-if="current.memo" class="mt-3 text-sm text-muted-foreground">{{ current.memo }}</p>

      <div class="ui-card mt-4 overflow-x-auto min-w-0">
        <table class="ui-table">
          <thead class="bg-muted"><tr>
            <th class="px-4 py-2 text-left">{{ t('chequesLineAccount') }}</th>
            <th class="px-4 py-2 text-left">{{ t('chequesLineDescription') }}</th>
            <th class="px-4 py-2 text-right">{{ t('chequesLineAmount') }}</th>
            <th class="px-4 py-2 text-right">{{ t('chequesLineTax') }}</th>
            <th v-if="companyFeatures.enabled('features_classes')" class="px-4 py-2 text-left">{{ t('documentLineClass') }}</th>
            <th v-if="companyFeatures.enabled('features_locations')" class="px-4 py-2 text-left">{{ t('documentLineLocation') }}</th>
          </tr></thead>
          <tbody class="divide-y divide-border">
            <tr v-for="line in current.lines" :key="line.id">
              <td class="px-4 py-2 wrap-anywhere">{{ accountLabel(line.account_id) }}</td>
              <td class="px-4 py-2 wrap-anywhere">{{ line.description || '—' }} <RouterLink v-if="accounts.some((account) => account.id === line.account_id && account.subtype === 'fixed_asset')" :to="{ name: 'accounting-assets-create', params: { company: slug }, query: { source_type: 'cheque_line', source_id: line.id } }" class="ml-2 text-primary underline">Create asset record</RouterLink></td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(line.amount_cents) }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(line.tax_cents + line.secondary_tax_cents) }}</td>
              <td v-if="companyFeatures.enabled('features_classes')" class="px-4 py-2 wrap-anywhere">{{ classes.find((row) => row.id === line.class_id)?.name || '—' }}</td>
              <td v-if="companyFeatures.enabled('features_locations')" class="px-4 py-2 wrap-anywhere">{{ locations.find((row) => row.id === line.location_id)?.name || '—' }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <p class="mt-4 text-right text-sm font-semibold">{{ t('chequesTotal') }}: <span class="ml-2 font-mono">{{ formatCents(current.amount_cents) }}</span></p>
      <AttachmentsPanel class="mt-4" :slug="slug" document-type="cheque" :document-id="current.id" />
    </section>
  </AppShell>
</template>
