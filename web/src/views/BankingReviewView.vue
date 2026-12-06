<script setup lang="ts">
import UiModal from '@/components/ui/UiModal.vue'
import { formAccountOptions, type FormAccountOption } from '@/reference/api'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { formatCents, type AccountingApi } from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import {
  bankRulesApi,
  type BankRuleOptions,
  isBankRuleCategory,
  type BankRuleAccountOption,
  type BankRuleContactOption,
  type BankRulesApi,
} from '@/banking/bankRulesApi'
import {
  bankingReviewApi,
  type BankingReviewApi,
  type BankStatementReviewLine,
  type BankStatementTransferPair,
} from '@/banking/reviewApi'
import { bankStatementImportApi, type BankStatementImportApi, type BankStatementOpenBill } from '@/banking/statementImportApi'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'

const props = defineProps<{
  api?: BankingReviewApi
  rules?: Pick<BankRulesApi, 'listOptions' | 'createFromStatementLine'>
  statement?: Pick<BankStatementImportApi, 'recordLine' | 'listOpenBills'>
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
}>()

const api = props.api ?? bankingReviewApi
const rules = props.rules ?? bankRulesApi
const statement = props.statement ?? bankStatementImportApi
const { t } = useI18n()
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const lines = ref<BankStatementReviewLine[]>([])
const pairs = ref<BankStatementTransferPair[]>([])
const accounts = ref<FormAccountOption[]>([])
const categories = ref<BankRuleAccountOption[]>([])
const contacts = ref<BankRuleContactOption[]>([])
const accountFilter = ref<number | null>(null)
const showExcluded = ref(false)
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const drafts = ref<Record<number, { account: number | null; contact: number | null }>>({})
const selected = ref<number[]>([])
const bulkCategory = ref<number | null>(null)
const bulkContact = ref<number | null>(null)
const taxCodes = ref<NonNullable<BankRuleOptions['purchase_tax_codes']>>([])
// line id => up to two purchase tax codes, first = primary. Seeded from the
// line's suggestion exactly like ManagesStatementLineTax::seedLineTax.
const lineTax = ref<Record<number, number[]>>({})
const splitLine = ref<BankStatementReviewLine | null>(null)
const splitRows = ref<Array<{ account_id: number | null; amount: string; tax_code_id: number | null; secondary_tax_code_id: number | null }>>([])
const payBillsLine = ref<BankStatementReviewLine | null>(null)
const payBillsRows = ref<Array<{ bill_id: number; bill_no: string; balance_cents: number; apply: string }>>([])
const payBillsTarget = ref(0)
const billOptions = ref<Record<number, BankStatementOpenBill[]>>({})
const recordAs = ref<Record<number, string>>({})
let reviewLoad = 0

const bankAccounts = computed(() =>
  accounts.value.filter((account) => account.active && (account.subtype === 'bank' || account.subtype === 'credit_card')),
)

const usableCategories = computed(() =>
  categories.value
    .filter((account) => isBankRuleCategory(account))
    .sort((left, right) => left.code.localeCompare(right.code, undefined, { numeric: true })),
)

function describe(err: unknown): string {
  if (err instanceof Error && err.message) return err.message
  return t('reviewEmpty')
}

async function perform(fn: () => Promise<void>): Promise<void> {
  if (busy.value) return
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    await fn()
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

function draft(line: BankStatementReviewLine) {
  if (!drafts.value[line.id]) {
    drafts.value = {
      ...drafts.value,
      [line.id]: {
        account: line.suggested_account_id ?? null,
        contact: line.suggested_contact_id ?? null,
      },
    }
  }
  return drafts.value[line.id]
}

async function loadBillOptions(line: BankStatementReviewLine): Promise<void> {
  const contact = draft(line).contact
  const slugAtStart = slug.value
  const loadAtStart = reviewLoad
  delete billOptions.value[line.id]
  recordAs.value[line.id] = ''
  if (!contact || line.amount_cents >= 0 || line.match_status === 'ignored') return
  const options = await statement.listOpenBills(slugAtStart, line.id, contact)
  if (slug.value === slugAtStart && loadAtStart === reviewLoad && draft(line).contact === contact) {
    billOptions.value[line.id] = options.filter((bill) => bill.open_balance_cents === -line.amount_cents)
  }
}

async function changeContact(line: BankStatementReviewLine): Promise<void> {
  recordAs.value[line.id] = ''
  try {
    await loadBillOptions(line)
  } catch (err) {
    errorText.value = describe(err)
  }
}

async function load(): Promise<void> {
  const currentLoad = ++reviewLoad
  billOptions.value = {}
  recordAs.value = {}
  loading.value = true
  loadError.value = ''
  try {
    const [reviewLines, transferPairs, accountList, options] = await Promise.all([
      api.list(slug.value, {
        ...(accountFilter.value ? { accountId: accountFilter.value } : {}),
        showExcluded: showExcluded.value,
      }),
      showExcluded.value ? Promise.resolve([]) : api.transferPairs(slug.value),
      (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'banking')),
      rules.listOptions(slug.value),
    ])
    lines.value = reviewLines
    pairs.value = transferPairs
    accounts.value = accountList
    categories.value = options.accounts
    contacts.value = options.contacts
    taxCodes.value = options.purchase_tax_codes ?? []
    seedLineTaxes(reviewLines)
    await Promise.allSettled(reviewLines.map(async (line) => {
      await loadBillOptions(line)
      if (currentLoad !== reviewLoad || draft(line).contact !== line.suggested_contact_id) return
      if (line.suggested_bill_id && billOptions.value[line.id]?.some((bill) => bill.id === line.suggested_bill_id)) {
        recordAs.value[line.id] = String(line.suggested_bill_id)
      } else if (line.suggested_bill_allocations?.length) {
        recordAs.value[line.id] = 'allocations'
      }
    }))
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

function usableTaxIds(ids: Array<number | null | undefined>): number[] {
  const usable = new Set(taxCodes.value.map((code) => code.id))
  const kept: number[] = []
  for (const id of ids) {
    if (typeof id === 'number' && usable.has(id) && !kept.includes(id)) {
      kept.push(id)
    }
  }
  return kept.slice(0, 2)
}

function seedLineTaxes(rows: BankStatementReviewLine[]): void {
  const next: Record<number, number[]> = {}
  for (const row of rows) {
    const ids = usableTaxIds([row.suggested_tax_code_id, row.suggested_secondary_tax_code_id])
    if (ids.length) next[row.id] = ids
  }
  lineTax.value = next
}

function lineTaxIds(line: BankStatementReviewLine): [number | null, number | null] {
  const ids = usableTaxIds(lineTax.value[line.id] ?? [])
  return [ids[0] ?? null, ids[1] ?? null]
}

function setLineTax(line: BankStatementReviewLine, slot: 0 | 1, value: string): void {
  const current = usableTaxIds(lineTax.value[line.id] ?? [])
  if (slot === 0) {
    current[0] = Number(value)
  } else {
    current[1] = Number(value)
  }
  const next = usableTaxIds(current)
  lineTax.value = { ...lineTax.value, [line.id]: next }
}

function secondaryTaxOptions(line: BankStatementReviewLine) {
  const [primary] = lineTaxIds(line)
  return taxCodes.value.filter((code) => code.id !== primary)
}

async function add(line: BankStatementReviewLine): Promise<void> {
  const selected = draft(line)
  const selection = recordAs.value[line.id]
  if (selection) {
    await perform(async () => {
      await statement.recordLine(slug.value, line.id, {
        account_id: 0,
        ...(selected.contact ? { contact_id: selected.contact } : {}),
        ...(selection === 'allocations' ? { bill_allocations: line.suggested_bill_allocations } : { bill_id: Number(selection) }),
      })
      statusText.value = t('reviewBillPaid')
      await load()
    })
    return
  }
  if (!selected.account) {
    errorText.value = t('reviewNoCategory')
    return
  }
  const [primaryTax, secondaryTax] = lineTaxIds(line)
  await perform(async () => {
    await statement.recordLine(slug.value, line.id, {
      account_id: selected.account as number,
      ...(selected.contact ? { contact_id: selected.contact } : {}),
      ...(primaryTax ? { tax_code_id: primaryTax } : {}),
      ...(secondaryTax ? { secondary_tax_code_id: secondaryTax } : {}),
    })
    statusText.value = t('reviewRecorded')
    await load()
  })
}

async function setExcluded(line: BankStatementReviewLine, excluded: boolean): Promise<void> {
  await perform(async () => {
    await api.setExcluded(slug.value, line.id, excluded)
    statusText.value = excluded ? t('reviewExcluded') : t('reviewIncluded')
    await load()
  })
}

async function recordTransfer(pair: BankStatementTransferPair): Promise<void> {
  await perform(async () => {
    await api.recordTransfer(slug.value, pair.out_id, pair.in_id)
    statusText.value = t('reviewTransferRecorded')
    await load()
  })
}

async function createRule(line: BankStatementReviewLine): Promise<void> {
  const selected = draft(line)
  if (!selected.account) {
    errorText.value = t('reviewNoCategory')
    return
  }
  await perform(async () => {
    await rules.createFromStatementLine(slug.value, {
      statement_line_id: line.id,
      action_account_id: selected.account as number,
      action_contact_id: selected.contact ?? 0,
    })
    await load()
  })
}

function statusLabel(status: string): string {
  return status
}

function toggleSelected(id: number): void {
  selected.value = selected.value.includes(id)
    ? selected.value.filter((value) => value !== id)
    : [...selected.value, id]
}

function selectAll(): void {
  selected.value = lines.value.map((line) => line.id)
}

function clearSelected(): void {
  selected.value = []
}

async function bulkCategorize(): Promise<void> {
  if (!bulkCategory.value || selected.value.length === 0) return
  await perform(async () => {
    const count = await api.bulkCategorize(slug.value, selected.value, bulkCategory.value as number, bulkContact.value)
    statusText.value = t('reviewBulkCategorized', { count })
    selected.value = []
    bulkCategory.value = null
    bulkContact.value = null
    await load()
  })
}

async function bulkExcluded(excluded: boolean): Promise<void> {
  if (selected.value.length === 0) return
  await perform(async () => {
    const count = await api.bulkExcluded(slug.value, selected.value, excluded)
    statusText.value = excluded ? t('reviewBulkExcluded', { count }) : t('reviewBulkIncluded', { count })
    selected.value = []
    await load()
  })
}

function openSplit(line: BankStatementReviewLine): void {
  splitLine.value = line
  splitRows.value = [{ account_id: null, amount: centsToDecimal(Math.abs(line.amount_cents)), tax_code_id: null, secondary_tax_code_id: null }]
}

function addSplitRow(): void {
  splitRows.value = [...splitRows.value, { account_id: null, amount: '', tax_code_id: null, secondary_tax_code_id: null }]
}

function removeSplitRow(index: number): void {
  splitRows.value = splitRows.value.filter((_, current) => current !== index)
}

function centsToDecimal(cents: number): string {
  return (cents / 100).toFixed(2)
}

function parseCents(value: string): number {
  const normalized = value.trim().replace(/,/g, '')
  if (!/^-?\d+(\.\d{1,2})?$/.test(normalized)) return 0
  return Math.round(Number(normalized) * 100)
}

async function saveSplit(): Promise<void> {
  const line = splitLine.value
  if (!line) return
  const rows = splitRows.value
    .filter((row) => row.account_id)
    .map((row) => ({
      account_id: row.account_id as number,
      amount_cents: parseCents(row.amount),
      ...(line.suggested_contact_id ? { contact_id: line.suggested_contact_id } : {}),
      ...(row.tax_code_id ? { tax_code_id: row.tax_code_id } : {}),
      ...(row.secondary_tax_code_id ? { secondary_tax_code_id: row.secondary_tax_code_id } : {}),
    }))
  if (rows.length === 0 || rows.some((row) => row.amount_cents <= 0)) {
    errorText.value = t('reviewSplitAmount')
    return
  }
  const total = rows.reduce((sum, row) => sum + row.amount_cents, 0)
  if (total !== Math.abs(line.amount_cents)) {
    errorText.value = t('reviewSplitTotal')
    return
  }
  await perform(async () => {
    await api.split(slug.value, line.id, line.suggested_contact_id ?? null, rows)
    splitLine.value = null
    splitRows.value = []
    statusText.value = t('reviewSplitRecorded')
    await load()
  })
}

async function openPayBills(line: BankStatementReviewLine): Promise<void> {
  const contactId = draft(line).contact
  if (!contactId) {
    errorText.value = t('reviewChoosePayee')
    return
  }
  await perform(async () => {
    const bills = await statement.listOpenBills(slug.value, line.id, contactId)
    const target = Math.abs(line.amount_cents)
    let remaining = target
    payBillsRows.value = bills.map((bill) => {
      const apply = Math.min(bill.open_balance_cents, remaining)
      remaining -= apply
      return { bill_id: bill.id, bill_no: bill.bill_no, balance_cents: bill.open_balance_cents, apply: centsToDecimal(apply) }
    })
    payBillsLine.value = line
    payBillsTarget.value = target
  })
}

function payBillsTotal(): number {
  return payBillsRows.value.reduce((sum, row) => sum + parseCents(row.apply), 0)
}

async function savePayBills(): Promise<void> {
  const line = payBillsLine.value
  if (!line) return
  const allocations = payBillsRows.value
    .filter((row) => parseCents(row.apply) > 0)
    .map((row) => ({ bill_id: row.bill_id, amount_cents: parseCents(row.apply) }))
  if (allocations.reduce((sum, row) => sum + row.amount_cents, 0) !== payBillsTarget.value) {
    errorText.value = t('reviewPayBillsTotal')
    return
  }
  const contactId = draft(line).contact
  await perform(async () => {
    await api.setBillSuggestion(slug.value, line.id, { allocations })
    await statement.recordLine(slug.value, line.id, {
      account_id: 0,
      ...(contactId ? { contact_id: contactId } : {}),
      bill_allocations: allocations,
    })
    payBillsLine.value = null
    payBillsRows.value = []
    statusText.value = t('reviewBillPaid')
    await load()
  })
}

onMounted(load)
</script>

<template>
  <AppShell>
    <p v-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
    <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ t('reviewTitle') }}</h1>
    <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('reviewIntro') }}</p>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <div class="mt-4 flex flex-wrap items-end gap-3">
      <label class="text-sm font-medium">
        {{ t('reviewAccount') }}
        <select v-model.number="accountFilter" data-testid="review-account" class="mt-1 rounded-md border border-border bg-card px-3 py-2" @change="load">
          <option :value="null">{{ t('reviewAllAccounts') }}</option>
          <option v-for="account in bankAccounts" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option>
        </select>
      </label>
      <label class="flex items-center gap-2 text-sm font-medium">
        <input v-model="showExcluded" type="checkbox" data-testid="review-show-excluded" @change="load" />
        {{ t('reviewShowExcluded') }}
      </label>
    </div>

    <section v-if="pairs.length && !showExcluded" class="ui-card mt-6 p-4" data-testid="review-transfer-pairs">
      <h2 class="text-lg font-semibold">{{ t('reviewTransferPairs') }}</h2>
      <table class="ui-table mt-3">
        <thead class="bg-muted">
          <tr>
            <th class="px-3 py-2">{{ t('reviewAccount') }}</th>
            <th class="px-3 py-2">{{ t('reviewDate') }}</th>
            <th class="px-3 py-2 text-right">{{ t('reviewAmount') }}</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="pair in pairs" :key="`${pair.out_id}-${pair.in_id}`" class="border-t border-border">
            <td class="px-3 py-2 wrap-anywhere">{{ pair.out_account_name }} → {{ pair.in_account_name }}</td>
            <td class="px-3 py-2 wrap-anywhere">{{ pair.txn_date }}</td>
            <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(pair.amount_cents) }}</td>
            <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
              <button type="button" class="text-sm underline" :data-testid="`record-transfer-${pair.out_id}`" @click="recordTransfer(pair)">
                {{ t('reviewRecordTransfer') }}
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </section>

    <UiModal v-if="splitLine" open :label="t('reviewSplitTitle')" class="max-w-[760px]" @close="splitLine = null">
      <section class="p-4" data-testid="review-split-panel">
        <h2 class="text-lg font-semibold">{{ t('reviewSplitTitle') }} · {{ splitLine.description }}</h2>
        <div v-for="(row, index) in splitRows" :key="index" class="mt-2 grid gap-2 sm:grid-cols-[2fr_1fr_1fr_1fr_auto]">
          <select v-model.number="row.account_id" class="rounded-md border border-border px-2 py-1" :data-testid="`review-split-account-${index}`">
            <option :value="null">{{ t('reviewCategory') }}</option>
            <option v-for="category in usableCategories" :key="category.id" :value="category.id">{{ category.code }} — {{ category.name }}</option>
          </select>
          <input v-model="row.amount" class="rounded-md border border-border bg-card px-2 py-1 text-right font-mono" inputmode="decimal" />
          <select v-if="splitLine.amount_cents < 0" v-model.number="row.tax_code_id" class="rounded-md border border-border bg-card px-2 py-1" :data-testid="`review-split-tax-${index}`">
            <option :value="null">—</option>
            <option v-for="code in taxCodes" :key="code.id" :value="code.id">{{ code.name }}</option>
          </select>
          <select v-if="splitLine.amount_cents < 0" v-model.number="row.secondary_tax_code_id" class="rounded-md border border-border bg-card px-2 py-1" :data-testid="`review-split-secondary-tax-${index}`">
            <option :value="null">—</option>
            <option v-for="code in taxCodes.filter((entry) => entry.id !== row.tax_code_id)" :key="code.id" :value="code.id">{{ code.name }}</option>
          </select>
          <button type="button" class="text-sm underline" @click="removeSplitRow(index)">{{ t('reviewRemove') }}</button>
        </div>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('reviewSplitTarget') }}: {{ formatCents(Math.abs(splitLine.amount_cents)) }}</p>
        <div class="mt-3 flex gap-2">
          <button type="button" class="text-sm underline" @click="addSplitRow">{{ t('reviewAddLine') }}</button>
          <button type="button" class="ui-button ui-button-primary ui-button-sm" data-testid="review-split-save" @click="saveSplit">{{ t('reviewSplitSave') }}</button>
          <button type="button" class="text-sm underline" @click="splitLine = null">{{ t('billPaymentsCancel') }}</button>
        </div>
      </section>
    </UiModal>

    <UiModal v-if="payBillsLine" open :label="t('reviewPayBillsTitle')" class="max-w-[680px]" @close="payBillsLine = null">
      <section class="p-4" data-testid="review-pay-bills-panel">
        <h2 class="text-lg font-semibold">{{ t('reviewPayBillsTitle') }} · {{ payBillsLine.description }}</h2>
        <table class="ui-table mt-3">
          <thead class="bg-muted"><tr><th class="px-2 py-1">{{ t('billPaymentsNumber') }}</th><th class="px-2 py-1 text-right">{{ t('reviewBalance') }}</th><th class="px-2 py-1 text-right">{{ t('reviewApply') }}</th></tr></thead>
          <tbody>
            <tr v-for="row in payBillsRows" :key="row.bill_id" class="border-t border-border">
              <td class="px-2 py-1 font-mono wrap-anywhere">{{ row.bill_no }}</td>
              <td class="px-2 py-1 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(row.balance_cents) }}</td>
              <td class="px-2 py-1 text-right whitespace-nowrap tabular-nums"><input v-model="row.apply" class="w-24 rounded-md border border-border px-2 py-1 text-right font-mono" inputmode="decimal" /></td>
            </tr>
          </tbody>
        </table>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('reviewApplyTotal') }}: {{ formatCents(payBillsTotal()) }} / {{ formatCents(payBillsTarget) }}</p>
        <div class="mt-3 flex gap-2">
          <button type="button" class="ui-button ui-button-primary ui-button-sm" data-testid="review-pay-bills-save" @click="savePayBills">{{ t('reviewPayBillsSave') }}</button>
          <button type="button" class="text-sm underline" @click="payBillsLine = null">{{ t('billPaymentsCancel') }}</button>
        </div>
      </section>
    </UiModal>

    <section class="ui-card mt-4 flex flex-wrap items-end gap-2 p-3" data-testid="review-bulk">
      <button type="button" class="text-sm underline" @click="selectAll">{{ t('reviewSelectAll') }}</button>
      <button type="button" class="text-sm underline" @click="clearSelected">{{ t('reviewClear') }}</button>
      <span class="text-sm text-muted-foreground">{{ t('reviewSelected', { count: selected.length }) }}</span>
      <select v-model.number="bulkCategory" class="rounded-md border border-border bg-card px-2 py-1" data-testid="review-bulk-category">
        <option :value="null">{{ t('reviewCategory') }}</option>
        <option v-for="category in usableCategories" :key="category.id" :value="category.id">{{ category.code }} — {{ category.name }}</option>
      </select>
      <select v-model.number="bulkContact" class="rounded-md border border-border bg-card px-2 py-1">
        <option :value="null">—</option>
        <option v-for="contact in contacts" :key="contact.id" :value="contact.id">{{ contact.display_name }}</option>
      </select>
      <button type="button" class="ui-button ui-button-primary ui-button-sm" :disabled="!bulkCategory || !selected.length" data-testid="review-bulk-categorize" @click="bulkCategorize">{{ t('reviewCategorize') }}</button>
      <button type="button" class="text-sm underline" :disabled="!selected.length" @click="bulkExcluded(true)">{{ t('reviewExclude') }}</button>
      <button type="button" class="text-sm underline" :disabled="!selected.length" @click="bulkExcluded(false)">{{ t('reviewInclude') }}</button>
    </section>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('billPaymentsLoading') }}</p>
    <div v-else class="ui-card mt-6 overflow-x-auto min-w-0" data-testid="review-table">
      <table class="ui-table">
        <thead class="bg-muted">
          <tr>
            <th class="px-3 py-2"></th>
            <th class="px-3 py-2">{{ t('reviewDate') }}</th>
            <th class="px-3 py-2">{{ t('reviewAccount') }}</th>
            <th class="px-3 py-2">{{ t('reviewDescription') }}</th>
            <th class="px-3 py-2 text-right">{{ t('reviewAmount') }}</th>
            <th class="px-3 py-2">{{ t('reviewCategory') }}</th>
            <th class="px-3 py-2">{{ t('reviewContact') }}</th>
            <th class="px-3 py-2">{{ t('reviewStatus') }}</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!lines.length">
            <td colspan="9" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('reviewEmpty') }}</td>
          </tr>
          <tr v-for="line in lines" :key="line.id" class="border-t border-border" :data-testid="`review-line-${line.id}`">
            <td class="px-3 py-2 wrap-anywhere"><input type="checkbox" :checked="selected.includes(line.id)" :data-testid="`review-select-${line.id}`" @change="toggleSelected(line.id)" /></td>
            <td class="px-3 py-2 whitespace-nowrap">{{ line.txn_date }}</td>
            <td class="px-3 py-2 wrap-anywhere">{{ line.account_code }} — {{ line.account_name }}</td>
            <td class="px-3 py-2 wrap-anywhere">{{ line.description }}</td>
            <td class="px-3 py-2 text-right font-mono whitespace-nowrap tabular-nums">{{ formatCents(line.amount_cents) }}</td>
            <td class="px-3 py-2 wrap-anywhere">
              <select v-model.number="draft(line).account" class="w-52 rounded-md border border-border bg-card px-2 py-1" :data-testid="`review-category-${line.id}`">
                <option :value="null">{{ t('reviewCategory') }}</option>
                <option v-for="category in usableCategories" :key="category.id" :value="category.id">{{ category.code }} — {{ category.name }}</option>
              </select>
              <div v-if="line.amount_cents < 0" class="mt-1 flex flex-col gap-1">
                <select
                  class="w-52 rounded-md border border-border bg-card px-2 py-1 text-xs"
                  :data-testid="`review-tax-primary-${line.id}`"
                  :value="lineTaxIds(line)[0] ?? ''"
                  :aria-label="t('documentLineTax')"
                  @change="setLineTax(line, 0, ($event.target as HTMLSelectElement).value)"
                >
                  <option value="">{{ t('reviewNoTax') }}</option>
                  <option v-for="code in taxCodes" :key="code.id" :value="code.id">{{ code.code }}</option>
                </select>
                <select
                  class="w-52 rounded-md border border-border bg-card px-2 py-1 text-xs"
                  :data-testid="`review-tax-secondary-${line.id}`"
                  :value="lineTaxIds(line)[1] ?? ''"
                  :aria-label="t('documentLineSecondTax')"
                  @change="setLineTax(line, 1, ($event.target as HTMLSelectElement).value)"
                >
                  <option value="">{{ t('reviewNoTax') }}</option>
                  <option v-for="code in secondaryTaxOptions(line)" :key="code.id" :value="code.id">{{ code.code }}</option>
                </select>
              </div>
              <select
                v-if="(billOptions[line.id]?.length || (line.suggested_bill_allocations?.length && draft(line).contact === line.suggested_contact_id)) && line.match_status !== 'ignored'"
                v-model="recordAs[line.id]"
                class="mt-1 w-52 rounded-md border border-border bg-card px-2 py-1 text-xs"
                :data-testid="`review-record-as-${line.id}`"
                aria-label="Record as"
              >
                <option value="">Record as expense</option>
                <option v-if="line.suggested_bill_allocations?.length && draft(line).contact === line.suggested_contact_id" value="allocations">
                  Pay {{ line.suggested_bill_allocations.length }} bills
                </option>
                <option v-for="bill in billOptions[line.id]" :key="bill.id" :value="String(bill.id)">
                  Pay bill {{ bill.bill_no || `#${bill.id}` }} ({{ formatCents(bill.open_balance_cents) }})
                </option>
              </select>
            </td>
            <td class="px-3 py-2 wrap-anywhere">
              <select v-model.number="draft(line).contact" @change="changeContact(line)" class="w-44 rounded-md border border-border bg-card px-2 py-1">
                <option :value="null">—</option>
                <option v-for="contact in contacts" :key="contact.id" :value="contact.id">{{ contact.display_name }}</option>
              </select>
            </td>
            <td class="px-3 py-2 wrap-anywhere">
              {{ statusLabel(line.match_status) }}
              <span v-if="line.covered_rule_name" class="ml-2 rounded bg-muted px-2 py-0.5 text-xs" :data-testid="`review-rule-badge-${line.id}`">{{ t('reviewRuleCovered', { name: line.covered_rule_name }) }}</span>
              <div
                v-if="line.match_status === 'suggested' && line.match_reason"
                class="mt-1 max-w-[16rem] text-xs text-muted-foreground"
                :data-testid="`review-reason-${line.id}`"
              >
                {{ line.match_reason }}
              </div>
            </td>
            <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
              <button v-if="line.match_status !== 'ignored'" type="button" class="text-sm underline" :data-testid="`add-line-${line.id}`" @click="add(line)">
                {{ t('reviewAdd') }}
              </button>
              <button type="button" class="ml-2 text-sm underline" :data-testid="`rule-line-${line.id}`" @click="createRule(line)">
                {{ t('reviewRule') }}
              </button>
              <button v-if="line.match_status !== 'ignored'" type="button" class="ml-2 text-sm underline" :data-testid="`split-line-${line.id}`" @click="openSplit(line)">
                {{ t('reviewSplit') }}
              </button>
              <button v-if="line.amount_cents < 0 && line.match_status !== 'ignored'" type="button" class="ml-2 text-sm underline" :data-testid="`pay-bills-${line.id}`" @click="openPayBills(line)">
                {{ t('reviewPayBills') }}
              </button>
              <button v-if="line.match_status !== 'ignored'" type="button" class="ml-2 text-sm underline" :data-testid="`exclude-line-${line.id}`" @click="setExcluded(line, true)">
                {{ t('reviewExclude') }}
              </button>
              <button v-else type="button" class="ml-2 text-sm underline" :data-testid="`include-line-${line.id}`" @click="setExcluded(line, false)">
                {{ t('reviewInclude') }}
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </AppShell>
</template>
