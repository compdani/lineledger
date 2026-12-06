<script setup lang="ts">
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import { formAccountOptions, type FormAccountOption, formReferenceOptions, formContactOptions, type FormContactOption } from '@/reference/api'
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
  type DepositAccountLineInput,
  type DepositDetail,
  type DepositLine,
  type DepositSummary,
  type DepositWritePayload,
  type DepositReceiptOption,
  type DepositReceiptExportFormat,
} from '@/banking/api'
import { contactsApi, type ContactRecord, type ContactsApi } from '@/contacts/api'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import { type ClassificationRow, type LocationRow, type ReferenceListsApi } from '@/reference/api'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import AppShell from '@/components/AppShell.vue'
import { useCompanyFeatures } from '@/companies/features'
import AttachmentsPanel from '@/components/AttachmentsPanel.vue'
import Notice from '@/components/Notice.vue'

const props = defineProps<{
  api?: BankingApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  contacts?: Pick<ContactsApi, 'listContacts'>
  lists?: Pick<ReferenceListsApi, 'get'>
  locks?: EditLocksApi
}>()

const api = props.api ?? bankingApi
const directory = props.contacts ?? contactsApi
const reference = props.lists ?? formReferenceOptions('deposits', () => route.params.id)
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
const isCreate = computed(() => route.name === 'deposits-create')
const isEdit = computed(() => route.name === 'deposits-edit')
const isShow = computed(() => route.name === 'deposits-show')
const isForm = computed(() => isCreate.value || isEdit.value)

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('documentUnexpectedError')
  },
})

interface ManualLine {
  key: number
  account_id: number | null
  contact_id: number | null
  description: string
  amount: string
  class_id: number | null
  location_id: number | null
  fund_id: number | null
}

interface ReceiptRow {
  source: 'sales' | 'customer'
  id: number
  number: string
  date: string
  contact: string
  payment: string
  reference: string
  amountCents: number
  selected: boolean
}

let nextLineKey = 0

function blankLine(): ManualLine {
  nextLineKey += 1
  return { key: nextLineKey, account_id: null, contact_id: null, description: '', amount: '', class_id: null, location_id: null, fund_id: null }
}

const deposits = ref<DepositSummary[]>([])
const current = ref<DepositDetail | null>(null)
const accounts = ref<FormAccountOption[]>([])
const contacts = ref<FormContactOption[]>([])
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
const formDate = ref(todayDateString())
const formMemo = ref('')
const formManualLines = ref<ManualLine[]>([])
const receiptRows = ref<ReceiptRow[]>([])
const receiptsLoading = ref(false)
const receiptsError = ref('')
const formError = ref('')
const homeCurrency = ref('')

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
const foreignBank = computed(() => {
  const currency = accounts.value.find((row) => row.id === formBank.value)?.currency_code
  return Boolean(currency && homeCurrency.value && currency !== homeCurrency.value)
})
const receiptColumns = [
  { key: 'date', label: 'depositsReceiptsColDate' },
  { key: 'number', label: 'depositsReceiptsColNumber' },
  { key: 'contact', label: 'depositsReceiptsColFrom' },
  { key: 'payment', label: 'depositsReceiptsColPayment' },
  { key: 'reference', label: 'depositsReceiptsColRef' },
  { key: 'amountCents', label: 'depositsReceiptsColAmount' },
] as const
type ReceiptSort = (typeof receiptColumns)[number]['key']
const receiptSort = ref<ReceiptSort>('date')
const receiptDescending = ref(false)
const exportingReceipts = ref(false)
const receiptExportFormats = [{ value: 'pdf', label: 'PDF' }, { value: 'csv', label: 'CSV' }, { value: 'xlsx', label: 'Excel' }] as const

const sortedReceipts = computed(() => [...receiptRows.value].sort((a, b) => {
  const left = a[receiptSort.value]
  const right = b[receiptSort.value]
  const order = typeof left === 'number' && typeof right === 'number'
    ? left - right
    : String(left).toLowerCase().localeCompare(String(right).toLowerCase())
  return receiptDescending.value ? -order : order
}))

function sortReceipts(key: ReceiptSort) {
  receiptDescending.value = receiptSort.value === key && !receiptDescending.value
  receiptSort.value = key
}

async function downloadReceiptExport(format: DepositReceiptExportFormat) {
  if (!api.exportDepositReceipts) return
  exportingReceipts.value = true
  receiptsError.value = ''
  try {
    const file = await api.exportDepositReceipts(slug.value, format, {
      deposit_id: current.value?.id,
      bank_account_id: formBank.value ?? undefined,
      date: formDate.value,
      rows: sortedReceipts.value.map(({ source, id, selected }) => ({ source, id, selected })),
    })
    const url = URL.createObjectURL(file.blob)
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = file.filename
    anchor.click()
    setTimeout(() => URL.revokeObjectURL(url), 0)
  } catch (err) {
    receiptsError.value = describe(err)
  } finally {
    exportingReceipts.value = false
  }
}

const selectedReceipts = computed(() => receiptRows.value.filter((row) => row.selected))
const allReceiptsSelected = computed(() => receiptRows.value.length > 0 && selectedReceipts.value.length === receiptRows.value.length)

function toggleAllReceipts() {
  const selected = !allReceiptsSelected.value
  for (const row of receiptRows.value) row.selected = selected
}
const manualTotal = computed(() => {
  let total = 0
  for (const line of formManualLines.value) {
    if (!line.account_id && !line.description.trim() && !line.amount.trim()) {
      continue
    }
    const cents = parseDecimalToCents(line.amount)
    total += cents ?? 0
  }
  return total
})
const formTotal = computed(() =>
  selectedReceipts.value.reduce((sum, row) => sum + row.amountCents, 0) + manualTotal.value,
)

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

function accountLabel(id: number | null | undefined): string {
  const account = accounts.value.find((row) => row.id === id)
  return account ? `${account.code} — ${account.name}` : '—'
}

async function loadDirectory(): Promise<void> {
  const [accountList, contactList, classList, locationList] = await Promise.all([
    (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'deposits', route.params.id)),
    loadContacts(),
    reference.get<ClassificationRow>(slug.value, 'classifications'),
    reference.get<LocationRow>(slug.value, 'locations'),
  ])
  accounts.value = accountList
  contacts.value = contactList
  classes.value = classList.items.filter((row) => !props.lists || row.is_active)
  locations.value = locationList.items.filter((row) => !props.lists || row.is_active)
}

async function loadContacts(): Promise<FormContactOption[]> {
  if (!props.contacts) return formContactOptions(slug.value, 'deposits', route.params.id)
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

async function loadReceipts(detail: DepositDetail | null): Promise<void> {
  receiptsLoading.value = true
  receiptsError.value = ''
  const rows = new Map<string, ReceiptRow>()
  try {
    const page = await api.listDepositReceipts(slug.value, detail?.id)
    homeCurrency.value = page.company_currency_code
    if (!detail) formDate.value = page.today
    for (const item of page.items) {
      rows.set(`${item.source}:${item.id}`, receiptRowFromPicker(item))
    }
  } catch (err) {
    receiptsError.value = describe(err)
  }
  for (const line of detail?.lines ?? []) {
    const source = line.sales_receipt_id ? 'sales' : line.customer_receipt_id ? 'customer' : ''
    const id = line.sales_receipt_id || line.customer_receipt_id || 0
    if (!source || !id) {
      continue
    }
    const key = `${source}:${id}`
    if (!rows.has(key)) {
      rows.set(key, receiptRowFromLine(line, source))
    }
    const row = rows.get(key)
    if (row) {
      row.selected = true
    }
  }
  receiptRows.value = [...rows.values()].sort((a, b) => a.date.localeCompare(b.date) || a.id - b.id)
  receiptsLoading.value = false
}

function receiptRowFromPicker(item: DepositReceiptOption): ReceiptRow {
  return {
    source: item.source,
    id: item.id,
    number: item.receipt_no,
    date: item.receipt_date,
    contact: item.contact_name,
    payment: item.payment_method,
    amountCents: item.amount_cents,
    reference: item.reference,
    selected: item.included,
  }
}

function receiptRowFromLine(line: DepositLine, source: 'sales' | 'customer'): ReceiptRow {
  return {
    source,
    id: (source === 'sales' ? line.sales_receipt_id : line.customer_receipt_id) ?? 0,
    number: (source === 'sales' ? line.sales_receipt_no : line.receipt_no) || line.description,
    date: '',
    contact: contacts.value.find((row) => row.id === line.contact_id)?.display_name ?? '',
    payment: '',
    reference: '',
    amountCents: line.amount_cents,
    selected: true,
  }
}

async function refreshList(): Promise<void> {
  await perform(async () => {
    const page = await api.listDeposits(slug.value, { search: search.value, page: listPage.value, per_page: 25 })
    deposits.value = page.items
    listMeta.value = page.meta ?? null
  })
}

function depositQuery(): Record<string, string> {
  return {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  }
}

function applyDepositSearch(): void {
  listPage.value = 1
  void router.replace({ query: depositQuery() })
  void refreshList()
}

function changeDepositPage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: depositQuery() })
  void refreshList()
}

async function loadRoute(): Promise<void> {
  loading.value = true
  errorText.value = ''
  statusText.value = ''
  loadError.value = ''
  formError.value = ''
  await lock.release()
  current.value = null
  receiptSort.value = 'date'
  receiptDescending.value = false
  receiptRows.value = []
  receiptsError.value = ''
  if (isCreate.value) {
    try {
      await loadDirectory()
      resetForm()
      const sourceID = Number(route.query.from)
      if (Number.isSafeInteger(sourceID) && sourceID > 0) {
        try {
          copyDeposit(await api.getDeposit(slug.value, sourceID))
        } catch (err) {
          if (!(err instanceof BankingApiError && err.status === 404)) throw err
        }
      }
      await loadReceipts(null)
    } catch (err) {
      loadError.value = describe(err)
    }
    loading.value = false
    return
  }
  if (isEdit.value || isShow.value) {
    if (!routeID.value) {
      loadError.value = t('depositsLoadFailed')
      loading.value = false
      return
    }
    try {
      await loadDirectory()
      const detail = await api.getDeposit(slug.value, routeID.value)
      current.value = detail
      if (isEdit.value) {
        if (detail.status === 'voided') {
          errorText.value = t('depositsActionFailed')
        } else {
          populateForm(detail)
          await lock.begin(slug.value, 'deposits', detail.record_id)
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
  formBank.value = bankAccounts.value.find((account) => account.active)?.id ?? null
  formNumber.value = ''
  formDate.value = todayDateString()
  formMemo.value = ''
  formManualLines.value = [blankLine()]
  formError.value = ''
}

function lineToDraft(line: DepositLine): ManualLine {
  nextLineKey += 1
  return {
    key: nextLineKey,
    account_id: line.account_id || null,
    contact_id: line.contact_id || null,
    description: line.description,
    amount: centsToDecimalString(line.amount_cents),
    class_id: line.class_id || null,
    location_id: line.location_id || null,
    fund_id: line.fund_id || null,
  }
}

function copyDeposit(detail: DepositDetail): void {
  formBank.value = detail.bank_account_id || null
  formMemo.value = detail.memo
  const manual = detail.lines.filter((line) => !line.sales_receipt_id && !line.customer_receipt_id)
  formManualLines.value = manual.length ? manual.map(lineToDraft) : [blankLine()]
}

function populateForm(detail: DepositDetail): void {
  copyDeposit(detail)
  formNumber.value = detail.deposit_no
  formDate.value = detail.deposit_date
  formError.value = ''
  void loadReceipts(detail)
}

function addManualLine(): void {
  formManualLines.value = [...formManualLines.value, blankLine()]
}

function removeManualLine(index: number): void {
  formManualLines.value = formManualLines.value.filter((_, position) => position !== index)
}

function buildPayload(post: boolean): DepositWritePayload | null {
  formError.value = ''
  if (!formBank.value) {
    formError.value = t('depositsRequiredBank')
    return null
  }
  if (!/^\d{4}-\d{2}-\d{2}$/.test(formDate.value.trim())) {
    formError.value = t('depositsRequiredDate')
    return null
  }
  if (foreignBank.value && selectedReceipts.value.length) {
    formError.value = 'A foreign-currency deposit cannot batch Undeposited Funds receipts.'
    return null
  }
  const lines: DepositWritePayload['lines'] = selectedReceipts.value.map((row) =>
    row.source === 'sales' ? { sales_receipt_id: row.id } : { customer_receipt_id: row.id })
  for (const line of formManualLines.value) {
    if (!line.account_id && !line.description.trim() && !line.amount.trim()) {
      continue
    }
    if (!line.account_id) {
      formError.value = t('depositsRequiredLines')
      return null
    }
    const cents = parseDecimalToCents(line.amount)
    if (cents === null || cents === 0) {
      formError.value = t('depositsInvalidAmount')
      return null
    }
    const row: DepositAccountLineInput = {
      account_id: line.account_id,
      description: line.description.trim(),
      amount_cents: cents,
    }
    if (line.contact_id) {
      row.contact_id = line.contact_id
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
  if (lines.length === 0) {
    formError.value = t('depositsRequiredLines')
    return null
  }
  if (formTotal.value === 0) {
    formError.value = t('depositsZeroTotal')
    return null
  }
  const payload: DepositWritePayload = {
    bank_account_id: formBank.value,
    deposit_date: formDate.value.trim(),
    memo: formMemo.value.trim(),
    lines,
  }
  if (formNumber.value.trim()) {
    payload.deposit_no = formNumber.value.trim()
  }
  if (post) {
    payload.post = true
  }
  return payload
}

async function save(post: boolean): Promise<void> {
  if (loading.value || loadError.value) return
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
      ? await api.updateDeposit(slug.value, editing.id, payload, lock.credentials.value)
      : await api.createDeposit(slug.value, payload)
    statusText.value = t(isEdit.value ? 'depositsUpdated' : 'depositsDraftSaved', { no: saved.deposit_no })
    await router.push({ name: 'deposits-show', params: { company: slug.value, id: saved.id } })
  })
}

async function withActionLease(recordId: string | undefined, run: () => Promise<void>): Promise<void> {
  if (recordId) {
    const claimed = await lock.begin(slug.value, 'deposits', recordId)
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

async function runAction(action: 'post' | 'void' | 'delete'): Promise<void> {
  const deposit = current.value
  if (!deposit) {
    return
  }
  if (action === 'void' && !window.confirm(t('depositsConfirmVoid', { no: deposit.deposit_no }))) {
    return
  }
  if (action === 'delete' && !window.confirm(t('depositsConfirmDelete', { no: deposit.deposit_no }))) {
    return
  }
  await withActionLease(deposit.record_id, async () => {
    await perform(async () => {
      if (action === 'delete') {
        await api.deleteDeposit(slug.value, deposit.id, lock.credentials.value)
        await router.push({ name: 'deposits', params: { company: slug.value } })
        return
      }
      const saved = await api.runDepositAction(slug.value, deposit.id, action, lock.credentials.value)
      current.value = saved
      statusText.value = t(action === 'post' ? 'depositsPosted' : 'depositsVoided', { no: saved.deposit_no })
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
        <RouterLink v-else :to="{ name: 'deposits', params: { company: slug } }" class="text-sm text-muted-foreground hover:underline">← Deposits</RouterLink>
        <h1 class="text-2xl leading-tight font-semibold tracking-tight">
          {{ isCreate ? t('depositsCreateHeading') : isEdit ? t('depositsEditHeading') : isShow ? (current ? 'Deposit ' + current.deposit_no : t('depositsTitle')) : t('depositsTitle') }}
        </h1>
        <p v-if="!isForm && !isShow" class="text-sm text-muted-foreground">{{ t('depositsIntro') }}</p>
      </div>
      <RouterLink
        v-if="!isForm && !isShow"
        :to="{ name: 'deposits-create', params: { company: slug } }"
        class="ui-button ui-button-primary"
        data-testid="new-deposit"
      >
        <UiIcon name="plus" class="size-4" />
        {{ t('depositsNew') }}
      </RouterLink>
    </div>

    <Notice v-if="loadError" kind="error" :message="loadError" class="mt-4" />
    <Notice v-if="errorText" kind="error" :message="errorText" class="mt-4" />
    <Notice v-if="statusText" kind="status" :message="statusText" class="mt-4" />
    <p v-if="loading" class="mt-5 text-sm text-muted-foreground" role="status">{{ t('depositsLoading') }}</p>

    <section v-else-if="!isForm && !isShow" class="mt-5">
      <form class="mt-4 flex flex-col gap-3 sm:flex-row" @submit.prevent="applyDepositSearch">
        <input v-model="search" type="search" :placeholder="t('depositsSearch')" class="ui-field px-3 py-2 text-sm sm:max-w-md" data-testid="deposit-search">
        <button type="submit" class="ui-button ui-button-outline">Search</button>
      </form>

      <p v-if="deposits.length === 0" class="mt-6 text-sm text-muted-foreground">{{ t('depositsEmpty') }}</p>
      <div v-if="deposits.length" class="mt-4 space-y-3 lg:hidden">
        <RouterLink
          v-for="deposit in deposits"
          :key="deposit.id"
          :to="{ name: 'deposits-show', params: { company: slug, id: deposit.id } }"
          class="ui-card block p-4 hover:bg-muted"
        >
          <div class="flex items-start justify-between gap-3">
            <span class="min-w-0 truncate font-mono font-semibold" :title="deposit.deposit_no">{{ deposit.deposit_no }}</span>
            <UiBadge :tone="statusTone(deposit.status)">{{ statusLabel(deposit.status) }}</UiBadge>
          </div>
          <p class="mt-1 text-sm wrap-anywhere">{{ deposit.memo }}</p>
          <p class="mt-1 text-sm text-muted-foreground wrap-anywhere">{{ deposit.bank_account_name }}</p>
          <div class="mt-3 flex flex-wrap items-end justify-between gap-2">
            <span class="text-xs text-muted-foreground">{{ deposit.deposit_date }}</span>
            <span class="font-mono font-semibold tabular-nums">{{ formatCents(deposit.amount_cents) }}</span>
          </div>
        </RouterLink>
      </div>
      <div v-if="deposits.length" class="ui-card mt-4 hidden min-w-0 overflow-x-auto lg:block">
        <table class="ui-table" data-testid="deposit-table">
          <thead class="bg-muted"><tr>
            <th class="px-4 py-2 text-left">{{ t('depositsColDate') }}</th>
            <th class="px-4 py-2 text-left">{{ t('depositsColNumber') }}</th>
            <th class="px-4 py-2 text-left">{{ t('depositsColBank') }}</th>
            <th class="px-4 py-2 text-left">{{ t('depositsColMemo') }}</th>
            <th class="px-4 py-2 text-right">{{ t('depositsColAmount') }}</th>
            <th class="px-4 py-2 text-left">{{ t('depositsColStatus') }}</th>
          </tr></thead>
          <tbody class="divide-y divide-border">
            <tr v-for="deposit in deposits" :key="deposit.id" :data-testid="`deposit-row-${deposit.id}`">
              <td class="px-4 py-2 whitespace-nowrap">{{ deposit.deposit_date }}</td>
              <td class="px-4 py-2 font-mono wrap-anywhere">
                <RouterLink :to="{ name: 'deposits-show', params: { company: slug, id: deposit.id } }" class="inline-block max-w-40 truncate align-bottom underline" :title="deposit.deposit_no">{{ deposit.deposit_no }}</RouterLink>
              </td>
              <td class="px-4 py-2 text-muted-foreground wrap-anywhere">{{ deposit.bank_account_name }}</td>
              <td class="px-4 py-2 wrap-anywhere">{{ deposit.memo || '—' }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(deposit.amount_cents) }}</td>
              <td class="px-4 py-2 wrap-anywhere">
                <UiBadge :tone="statusTone(deposit.status)" :data-testid="`deposit-status-${deposit.id}`">{{ statusLabel(deposit.status) }}</UiBadge>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <div v-if="listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm" data-testid="deposit-pagination">
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page <= 1 || busy" data-testid="deposit-previous" @click="changeDepositPage(listMeta.page - 1)">{{ t('depositsPrevious') }}</button>
        <span class="text-muted-foreground">{{ t('depositsPageOf', { page: listMeta.page, pages: listMeta.total_pages }) }}</span>
        <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page >= listMeta.total_pages || busy" data-testid="deposit-next" @click="changeDepositPage(listMeta.page + 1)">{{ t('depositsNext') }}</button>
      </div>
    </section>

    <section v-else-if="isForm" class="mt-5">
      <Notice v-if="formError" kind="error" :message="formError" class="mb-3" />
      <Notice v-if="lock.message.value" kind="error" :message="lock.message.value" class="mb-3" />
      <form class="space-y-5" data-testid="deposit-form" @submit.prevent="save(false)">
        <fieldset :disabled="busy || lock.blocked.value" class="space-y-5">
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="block text-sm">
              <span class="font-medium">{{ t('depositsBankAccount') }}</span>
              <select v-model="formBank" class="ui-field mt-1 px-3 py-2" data-testid="deposit-bank">
                <option :value="null">{{ t('depositsBankPlaceholder') }}</option>
                <option v-for="account in bankOptions" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option>
              </select>
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('depositsNumber') }}</span>
              <input v-model="formNumber" class="ui-field mt-1 px-3 py-2" data-testid="deposit-number">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('depositsDate') }}</span>
              <input v-model="formDate" type="date" class="ui-field mt-1 px-3 py-2" data-testid="deposit-date">
            </label>
            <label class="block text-sm">
              <span class="font-medium">{{ t('depositsMemo') }}</span>
              <input v-model="formMemo" class="ui-field mt-1 px-3 py-2" data-testid="deposit-memo">
            </label>
          </div>

          <div>
            <div class="flex flex-wrap items-center justify-between gap-2">
              <h2 class="text-lg font-semibold">{{ t('depositsReceiptsHeading') }}</h2>
              <details v-if="!receiptsLoading && sortedReceipts.length && api.exportDepositReceipts" class="relative">
                <summary class="cursor-pointer rounded-md border border-border px-3 py-2 text-sm">{{ t('depositsReceiptsExport') }}</summary>
                <div class="absolute right-0 z-10 rounded-md border border-border bg-card p-1 shadow">
                  <button v-for="format in receiptExportFormats" :key="format.value" type="button" class="block w-full px-3 py-1 text-left text-sm hover:bg-muted"
                    :disabled="exportingReceipts" @click="downloadReceiptExport(format.value)">{{ format.label }}</button>
                </div>
              </details>
            </div>
            <p class="mt-1 text-sm text-muted-foreground">{{ t('depositsReceiptsIntro') }}</p>
            <Notice v-if="receiptsError" kind="error" :message="receiptsError" class="mt-3" />
            <p v-if="receiptsLoading" class="mt-3 text-sm text-muted-foreground" role="status">{{ t('depositsLoading') }}</p>
            <p v-else-if="receiptRows.length === 0" class="mt-3 text-sm text-muted-foreground">{{ t('depositsReceiptsNone') }}</p>
            <div v-else class="ui-card mt-3 overflow-x-auto min-w-0">
              <table class="ui-table" data-testid="deposit-receipts">
                <thead class="bg-muted"><tr>
                  <th class="px-3 py-2 text-left" scope="col">
                    <input type="checkbox" :checked="allReceiptsSelected" :disabled="foreignBank && !allReceiptsSelected"
                      :aria-label="t('depositsReceiptsSelectAll')" @change="toggleAllReceipts">
                  </th>
                  <th v-for="column in receiptColumns" :key="column.key" scope="col"
                    class="px-3 py-2" :class="column.key === 'amountCents' ? 'text-right' : 'text-left'"
                    :aria-sort="receiptSort === column.key ? (receiptDescending ? 'descending' : 'ascending') : undefined">
                    <button type="button" @click="sortReceipts(column.key)">
                      {{ t(column.label) }}
                      <span v-if="receiptSort === column.key" aria-hidden="true">{{ receiptDescending ? '↓' : '↑' }}</span>
                    </button>
                  </th>
                </tr></thead>
                <tbody class="divide-y divide-border">
                  <tr v-for="row in sortedReceipts" :key="`${row.source}:${row.id}`" :data-testid="`deposit-receipt-${row.id}`">
                    <td class="px-3 py-2 wrap-anywhere"><input v-model="row.selected" type="checkbox" :disabled="foreignBank && !row.selected" :aria-label="row.number"></td>
                    <td class="px-3 py-2 wrap-anywhere">{{ row.date || '—' }}</td>
                    <td class="px-3 py-2 font-mono wrap-anywhere">{{ row.number }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ row.contact || '—' }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ row.payment || '—' }}</td>
                    <td class="px-3 py-2 wrap-anywhere">{{ row.reference || '—' }}</td>
                    <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(row.amountCents) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>

          <div class="space-y-3">
            <div class="flex items-center justify-between">
              <div>
                <h2 class="text-lg font-semibold">{{ t('depositsOtherHeading') }}</h2>
                <p class="text-sm text-muted-foreground">{{ t('depositsOtherIntro') }}</p>
              </div>
              <button type="button" class="ui-button ui-button-outline ui-button-sm" data-testid="deposit-add-line" @click="addManualLine">{{ t('depositsAddLine') }}</button>
            </div>
            <div v-for="(line, index) in formManualLines" :key="line.key" class="ui-card p-3">
              <div class="grid gap-3 sm:grid-cols-[minmax(0,1.25fr)_minmax(0,1.6fr)_6rem_9rem]">
                <label class="block text-xs min-w-0">
                  <span>{{ t('depositsLineAccount') }}</span>
                  <UiAccountCombo
                    v-model="line.account_id"
                    :options="selectableAccounts.map((account) => ({ value: account.id, label: `${account.code} — ${account.name}` }))"
                    :placeholder="t('depositsLineAccountPlaceholder')"
                    :aria-label="t('depositsLineAccountPlaceholder')"
                    :data-testid="index === 0 ? 'deposit-line-account' : undefined"
                    clearable
                  />
                </label>
                <label class="block text-xs min-w-0">
                  <span>{{ t('depositsLineDescription') }}</span>
                  <input v-model="line.description" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'deposit-line-description' : undefined">
                </label>
                <label class="block text-xs">
                  <span>{{ t('depositsLineAmount') }}</span>
                  <input v-model="line.amount" inputmode="decimal" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'deposit-line-amount' : undefined">
                </label>
                <label class="block text-xs">
                  <span>{{ t('depositsLineContact') }}</span>
                  <select v-model="line.contact_id" class="ui-field mt-1 px-2 py-1.5">
                    <option :value="null">{{ t('depositsLineContactPlaceholder') }}</option>
                    <option v-for="contact in contacts" :key="contact.id" :value="contact.id">{{ contact.display_name }}</option>
                  </select>
                </label>
                <label v-if="companyFeatures.enabled('features_classes')" class="block text-xs">
                  <span>{{ t('documentLineClass') }}</span>
                  <select v-model="line.class_id" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'deposit-line-class' : undefined">
                    <option :value="null">{{ t('documentLineNone') }}</option>
                    <option v-for="option in classes" :key="option.id" :value="option.id">{{ option.name }}</option>
                  </select>
                </label>
                <label v-if="companyFeatures.enabled('features_locations')" class="block text-xs">
                  <span>{{ t('documentLineLocation') }}</span>
                  <select v-model="line.location_id" class="ui-field mt-1 px-2 py-1.5" :data-testid="index === 0 ? 'deposit-line-location' : undefined">
                    <option :value="null">{{ t('documentLineNone') }}</option>
                    <option v-for="option in locations" :key="option.id" :value="option.id">{{ option.name }}</option>
                  </select>
                </label>
                <div class="flex items-end justify-end text-xs sm:col-start-4">
                  <button type="button" class="ui-button ui-button-outline ui-button-sm" @click="removeManualLine(index)">{{ t('depositsRemoveLine') }}</button>
                </div>
              </div>
            </div>
          </div>

          <div class="flex justify-end text-sm font-semibold">
            {{ t('depositsTotal') }}: <span class="ml-2 font-mono" data-testid="deposit-total">{{ formatCents(formTotal) }}</span>
          </div>

          <div class="flex flex-wrap gap-3">
            <button type="submit" class="ui-button ui-button-primary" data-testid="deposit-save">
              {{ isEdit ? t('depositsSave') : t('depositsSaveDraft') }}
            </button>
            <button v-if="!isEdit" type="button" class="ui-button ui-button-outline" data-testid="deposit-save-post" @click="save(true)">
              {{ t('depositsSaveAndPost') }}
            </button>
            <RouterLink :to="{ name: isEdit && current ? 'deposits-show' : 'deposits', params: isEdit && current ? { company: slug, id: current.id } : { company: slug } }" class="ui-button ui-button-outline">
              {{ t('depositsCancel') }}
            </RouterLink>
          </div>
        </fieldset>
      </form>
    </section>

    <section v-else-if="current" class="mt-5" data-testid="deposit-show">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="min-w-0">
          <p class="text-sm text-muted-foreground">{{ current.deposit_date }} · {{ current.bank_account_name }}</p>
          <div class="mt-2 flex items-center gap-2">
            <UiBadge :tone="statusTone(current.status)" data-testid="deposit-show-status">{{ statusLabel(current.status) }}</UiBadge>
            <span v-if="current.journal_entry_id" class="text-sm text-muted-foreground">{{ t('depositsJournalEntry') }} #{{ current.journal_entry_id }}</span>
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <RouterLink v-if="current.status !== 'voided'" :to="{ name: 'deposits-edit', params: { company: slug, id: current.id } }" class="ui-button ui-button-outline" data-testid="deposit-edit">{{ t('depositsEdit') }}</RouterLink>
          <button v-if="current.status === 'draft'" type="button" class="ui-button ui-button-primary" data-testid="deposit-post" @click="runAction('post')">{{ t('depositsPost') }}</button>
          <RouterLink :to="{ name: 'deposits-create', params: { company: slug }, query: { from: current.id } }" class="ui-button ui-button-outline" data-testid="deposit-duplicate">Duplicate</RouterLink>
          <button v-if="current.status === 'posted'" type="button" class="rounded-md border border-destructive px-4 py-2 text-sm text-destructive" data-testid="deposit-void" @click="runAction('void')">{{ t('depositsVoid') }}</button>
          <button v-if="current.status === 'draft'" type="button" class="rounded-md border border-destructive px-4 py-2 text-sm text-destructive" data-testid="deposit-delete" @click="runAction('delete')">{{ t('depositsDelete') }}</button>
        </div>
      </div>
      <p v-if="current.memo" class="mt-3 text-sm text-muted-foreground">{{ current.memo }}</p>

      <div class="ui-card mt-4 overflow-x-auto min-w-0">
        <table class="ui-table">
          <thead class="bg-muted"><tr>
            <th class="px-4 py-2 text-left">{{ t('depositsLineAccount') }}</th>
            <th class="px-4 py-2 text-left">{{ t('depositsLineDescription') }}</th>
            <th class="px-4 py-2 text-right">{{ t('depositsLineAmount') }}</th>
            <th v-if="companyFeatures.enabled('features_classes')" class="px-4 py-2 text-left">{{ t('documentLineClass') }}</th>
            <th v-if="companyFeatures.enabled('features_locations')" class="px-4 py-2 text-left">{{ t('documentLineLocation') }}</th>
          </tr></thead>
          <tbody class="divide-y divide-border">
            <tr v-for="line in current.lines" :key="line.id">
              <td class="px-4 py-2 wrap-anywhere">{{ line.sales_receipt_id ? `${t('depositsReceiptsColNumber')} ${line.sales_receipt_no || ''}` : line.customer_receipt_id ? `${t('depositsReceiptsColNumber')} ${line.receipt_no || ''}` : accountLabel(line.account_id) }}</td>
              <td class="px-4 py-2 wrap-anywhere">{{ line.description || '—' }}</td>
              <td class="px-4 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(line.amount_cents) }}</td>
              <td v-if="companyFeatures.enabled('features_classes')" class="px-4 py-2 wrap-anywhere">{{ classes.find((row) => row.id === line.class_id)?.name || '—' }}</td>
              <td v-if="companyFeatures.enabled('features_locations')" class="px-4 py-2 wrap-anywhere">{{ locations.find((row) => row.id === line.location_id)?.name || '—' }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <p class="mt-4 text-right text-sm font-semibold">{{ t('depositsTotal') }}: <span class="ml-2 font-mono">{{ formatCents(current.amount_cents) }}</span></p>
      <AttachmentsPanel class="mt-4" :slug="slug" document-type="deposit" :document-id="current.id" />
    </section>
  </AppShell>
</template>
