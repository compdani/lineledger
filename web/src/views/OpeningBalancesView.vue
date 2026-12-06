<script setup lang="ts">
import { identifierLabel } from '@/format'
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import UiModal from '@/components/ui/UiModal.vue'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import { clientFor } from '@/auth/clients'
import { centsToDecimalString, formatCents, parseDecimalToCents } from '@/accounting/api'
import { useServerEditLock } from '@/editlock/useEditLock'

interface Account {
  id: number
  code: string
  name: string
  subtype: string
  currency: string
  target: boolean
  debit_cents: number
  credit_cents: number
  actual_cents: number
  cheques_cents: number
  deposits_cents: number
}
interface Contact {
  id: number
  name: string
  currency: string
  customer: boolean
  vendor: boolean
  receivable_cents: number
  payable_cents: number
  receivable_number: string
  payable_number: string
}
interface Item {
  id: number
  record_id: string
  kind: string
  bank_id: number
  date: string
  number: string
  name: string
  amount_cents: number
  memo: string
}
interface Workspace {
  payroll?: { total: number; with_opening: number }
  home_currency: string
  as_of_date: string
  finalized: boolean
  apply_error: string
  dirty: boolean
  journal_id: number
  accounts: Account[]
  contacts: Contact[]
  items: Item[]
  receivables_detail_cents: number
  payables_detail_cents: number
}
interface ImportResult {
  rows: { row: number; name: string; amount_cents: number; action: string }[]
  errors: { row: number; message: string }[]
}

const tabs = [
  { path: '', label: 'Overview', template: '' },
  { path: 'trial-balance', label: 'Trial balance', template: 'trial_balance' },
  { path: 'receivables', label: 'Receivables', template: 'customer_balances' },
  { path: 'payables', label: 'Payables', template: 'vendor_balances' },
  { path: 'cheques', label: 'Outstanding checks', template: 'outstanding_cheques' },
  { path: 'deposits', label: 'Deposits in transit', template: 'deposits_in_transit' },
]
const route = useRoute()
const slug = computed(() => String(route.params.company ?? ''))
const tab = computed(() => tabs.find((item) => route.name === `opening-balances-${item.path}`) ?? tabs[0])
const companyPath = computed(() => `/${encodeURIComponent(slug.value)}/opening-balances`)
const apiPath = computed(() => `/api/lineledger/companies${companyPath.value}`)
const endpoint = computed(() => apiPath.value + (tab.value.path ? '/' + tab.value.path : ''))
const workspace = ref<Workspace>()
const asOf = ref('')
const error = ref('')
const busy = ref(false)
const loading = ref(true)
const search = ref('')
const customer = computed(() => tab.value.path === 'receivables')
const cheque = computed(() => tab.value.path === 'cheques')
const targets = computed(() => workspace.value?.accounts.filter((account) => account.target) ?? [])
const banks = computed(() => workspace.value?.accounts.filter((account) => account.subtype === 'bank' && account.currency === homeCurrency.value) ?? [])
const contacts = computed(() => workspace.value?.contacts.filter((c) =>
  (customer.value ? c.customer : c.vendor) && c.name.toLowerCase().includes(search.value.trim().toLowerCase())) ?? [])
const items = computed(() => workspace.value?.items.filter((item) => item.kind === (cheque.value ? 'cheque' : 'deposit')) ?? [])
const bankStatus = computed(() => workspace.value?.accounts.filter((account) =>
  ((account.subtype === 'bank' || account.subtype === 'credit_card') && account.target) || account.cheques_cents || account.deposits_cents) ?? [])
const accountsByID = computed(() => new Map(workspace.value?.accounts.map((account) => [account.id, account])))
const homeCurrency = computed(() => workspace.value?.home_currency ?? 'USD')
const lock = useServerEditLock({ onError: showError })
const targetEdit = ref({ id: 0, debit: '', credit: '' })
const contactDrafts = ref<Record<number, { number: string; amount: string }>>({})
const itemEdit = ref<{
  id: number; record_id: string; bank_id: number; date: string; number: string; name: string; amount: string; memo: string
}>()
const importStep = ref('')
const file = ref<File>()
const preview = ref<ImportResult>()
let requestGeneration = 0

async function request(path: string, init: RequestInit = {}): Promise<Response> {
  const headers = new Headers(init.headers)
  const token = clientFor('staff').authStore.token
  if (token) headers.set('Authorization', `Bearer ${token}`)
  const response = await fetch(path, { ...init, headers })
  if (!response.ok) {
    const details = await response.json().catch(() => ({}))
    throw new Error(details.message || `The request failed (${response.status}).`)
  }
  return response
}

function showError(cause: unknown) {
  error.value = cause instanceof Error ? cause.message : 'The request could not be completed.'
}

async function load(savedContact?: number) {
  const generation = ++requestGeneration
  loading.value = true
  try {
    const next: Workspace = await (await request(endpoint.value)).json()
    if (generation !== requestGeneration) return
    workspace.value = next
    asOf.value = next.as_of_date
    contactDrafts.value = Object.fromEntries(next.contacts.map((contact) => {
      const amount = customer.value ? contact.receivable_cents : contact.payable_cents
      const number = customer.value ? contact.receivable_number : contact.payable_number
      const previous = contactDrafts.value[contact.id]
      if (savedContact !== undefined && savedContact !== contact.id && previous) return [contact.id, previous]
      return [contact.id, {
        number: number || (!amount && savedContact === contact.id ? previous?.number || '' : ''),
        amount: amount ? centsToDecimalString(amount) : '',
      }]
    }))
  } catch (cause) {
    if (generation === requestGeneration) showError(cause)
  } finally {
    if (generation === requestGeneration) loading.value = false
  }
}

watch(endpoint, () => {
  workspace.value = undefined
  error.value = ''
  search.value = ''
  contactDrafts.value = {}
  targetEdit.value = { id: 0, debit: '', credit: '' }
  itemEdit.value = undefined
  importStep.value = tab.value.template
  file.value = undefined
  preview.value = undefined
  void lock.release()
  void load()
}, { immediate: true })

function cents(input: string): number {
  const cleaned = input.replace(/[\s,]/g, '')
  if (!cleaned) return 0
  const value = /^-?(?:\d+(?:\.\d{1,2})?|\.\d{1,2})$/.test(cleaned) ? parseDecimalToCents(cleaned) : null
  if (value === null) throw new Error('Enter a valid amount, such as 100.00.')
  return value
}

async function save(command: Record<string, unknown>, useLease = false, savedContact?: number): Promise<boolean> {
  if (busy.value) return false
  const generation = requestGeneration
  error.value = ''
  busy.value = true
  try {
    const lease = useLease ? lock.credentials.value : undefined
    const headers: Record<string, string> = { 'Content-Type': 'application/json' }
    if (lease) {
      headers['X-Edit-Lock-Token'] = lease.token
      headers['X-Edit-Lock-Version'] = lease.version
    }
    await request(endpoint.value, { method: 'POST', headers, body: JSON.stringify(command) })
    if (generation === requestGeneration) await load(savedContact)
    return true
  } catch (cause) {
    if (generation === requestGeneration) showError(cause)
    return false
  } finally {
    busy.value = false
  }
}

function editTarget(row: Account) {
  targetEdit.value = { id: row.id, debit: row.debit_cents ? centsToDecimalString(row.debit_cents) : '', credit: row.credit_cents ? centsToDecimalString(row.credit_cents) : '' }
}

async function saveTarget() {
  const { id, debit, credit } = targetEdit.value
  try {
    if (await save({ action: 'save', id, debit_cents: cents(debit), credit_cents: cents(credit) })) {
      targetEdit.value = { id: 0, debit: '', credit: '' }
    }
  } catch (cause) { showError(cause) }
}

async function saveContact(id: number) {
  const draft = contactDrafts.value[id]
  try {
    await save({ action: 'save', id, number: draft.number, amount_cents: cents(draft.amount) }, false, id)
  } catch (cause) { showError(cause) }
}

async function editItem(item?: Item) {
  error.value = ''
  await lock.release()
  itemEdit.value = item ? {
    id: item.id, record_id: item.record_id, bank_id: item.bank_id, date: item.date, number: item.number, name: item.name,
    amount: centsToDecimalString(item.amount_cents), memo: item.memo,
  } : { id: 0, record_id: '', bank_id: 0, date: asOf.value, number: '', name: '', amount: '', memo: '' }
  if (item) await lock.begin(slug.value, tab.value.path, item.record_id)
}

async function closeItem() {
  itemEdit.value = undefined
  await lock.release()
}

async function saveItem() {
  const item = itemEdit.value
  if (!item || lock.blocked.value) return
  const { amount, ...details } = item
  try {
    if (await save({ ...details, action: 'save', amount_cents: cents(amount) }, item.id !== 0)) await closeItem()
  } catch (cause) { showError(cause) }
}

async function loadImport(commit: boolean) {
  if (!file.value || !importStep.value || busy.value) return
  const data = new FormData()
  data.set('file', file.value)
  busy.value = true
  error.value = ''
  try {
    preview.value = await (await request(`${apiPath.value}/import/${importStep.value}/${commit ? 'commit' : 'preview'}`, {
      method: 'POST', body: data,
    })).json()
    if (commit && preview.value?.errors.length === 0) {
      file.value = undefined
      preview.value = undefined
      await load()
    }
  } catch (cause) { showError(cause) } finally { busy.value = false }
}

async function downloadTemplate() {
  error.value = ''
  try {
    const response = await request(`${apiPath.value}/templates/${importStep.value}`)
    const url = URL.createObjectURL(await response.blob())
    const link = document.createElement('a')
    link.href = url
    link.download = `opening-balances-${importStep.value}-template.csv`
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 0)
  } catch (cause) { showError(cause) }
}

function total(field: 'debit_cents' | 'credit_cents') {
  return targets.value.reduce((sum, account) => sum + account[field], 0)
}

function controlValue(subtype: string, actual: boolean) {
  return (workspace.value?.accounts ?? []).filter((account) => account.subtype === subtype)
    .reduce((sum, account) => sum + (actual ? account.actual_cents : account.debit_cents - account.credit_cents), 0)
}

const equity = computed(() => workspace.value?.accounts.find((account) =>
  account.subtype === 'equity' && ['Opening Balance Equity', 'Opening Balance Net Assets'].includes(account.name)))

function changeFinalized(finalize: boolean) {
  if (window.confirm(finalize ? 'Finalize opening balances and lock the books through the as-of date?' : 'Reopen opening balances for editing?')) {
    void save({ action: finalize ? 'finalize' : 'reopen' })
  }
}

function removeItem(item: Item) {
  if (window.confirm(`Void ${item.number}?`)) void save({ action: 'remove', id: item.id })
}
</script>

<template>
  <AppShell>
    <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ tab.path ? tab.label : 'Opening balances' }}</h1>
    <nav aria-label="Opening balances" class="my-4 flex flex-wrap border-b border-border">
      <RouterLink v-for="item in tabs" :key="item.path" :to="companyPath + (item.path ? '/' + item.path : '')"
        class="ui-tab" :aria-current="item.path === tab.path ? 'page' : undefined">{{ item.label }}</RouterLink>
    </nav>
    <Notice v-if="error" kind="error" :message="error" />
    <p v-if="loading && !workspace" role="status">Loading opening balances…</p>
    <template v-if="workspace">
      <p class="mb-3 text-sm text-muted-foreground">As of {{ workspace.as_of_date }} · {{ workspace.finalized ? 'Finalized' : 'Active' }}</p>
      <div v-if="workspace.apply_error || workspace.dirty" role="status" class="mb-4 rounded-md border p-3">
        {{ workspace.apply_error || 'The books have pending opening balance changes.' }}
        <button v-if="!workspace.finalized" class="ml-2 text-primary underline" :disabled="busy" @click="save({ action: 'retry' })">Retry apply</button>
      </div>

      <div v-if="!tab.path" class="space-y-5">
        <form class="flex flex-wrap items-end gap-3" @submit.prevent="save({ action: 'save', as_of_date: asOf })">
          <label class="grid gap-1 text-sm">As-of date <input v-model="asOf" type="date" :disabled="workspace.finalized" required /></label>
          <button v-if="!workspace.finalized" type="submit" :disabled="busy">Save date</button>
          <button type="button" :disabled="busy" @click="changeFinalized(!workspace.finalized)">{{ workspace.finalized ? 'Reopen' : 'Finalize and lock' }}</button>
        </form>
        <div class="grid gap-4 sm:grid-cols-2">
          <section class="ui-card space-y-3 p-4">
            <h2 class="font-semibold">Draft trial balance</h2>
            <dl class="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 text-sm">
              <dt>Target debits</dt><dd class="text-right font-mono">{{ formatCents(total('debit_cents')) }}</dd>
              <dt>Target credits</dt><dd class="text-right font-mono">{{ formatCents(total('credit_cents')) }}</dd>
              <dt>Imbalance</dt><dd class="text-right font-mono">{{ formatCents(total('debit_cents') - total('credit_cents')) }}</dd>
            </dl>
            <RouterLink :to="companyPath + '/trial-balance'" class="ui-button ui-button-outline ui-button-sm">View draft trial balance</RouterLink>
          </section>
          <section class="ui-card space-y-3 p-4">
            <h2 class="font-semibold">Unexplained balance</h2>
            <p class="font-mono text-lg">{{ formatCents(equity ? equity.actual_cents - equity.debit_cents + equity.credit_cents : 0) }}</p>
            <p class="text-sm text-muted-foreground">Opening Balance Equity posted: {{ formatCents(equity?.actual_cents ?? 0) }}</p>
          </section>
          <section
            v-for="item in ([
              { path: 'receivables', label: 'Customers owe you (AR)', subtype: 'accounts_receivable', sign: 1, detail: workspace.receivables_detail_cents },
              { path: 'payables', label: 'You owe vendors (AP)', subtype: 'accounts_payable', sign: -1, detail: workspace.payables_detail_cents },
            ] as const)"
            :key="item.path"
            class="ui-card space-y-3 p-4"
          >
            <h2 class="font-semibold">{{ item.label }}</h2>
            <dl class="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 text-sm">
              <dt>Draft target</dt><dd class="text-right font-mono">{{ formatCents(item.sign * controlValue(item.subtype, false)) }}</dd>
              <dt>Entered per contact</dt><dd class="text-right font-mono">{{ formatCents(item.detail) }}</dd>
              <dt>Posted</dt><dd class="text-right font-mono">{{ formatCents(item.sign * controlValue(item.subtype, true)) }}</dd>
              <dt>Still to explain</dt><dd class="text-right font-mono">{{ formatCents(Math.abs(controlValue(item.subtype, false) - controlValue(item.subtype, true))) }}</dd>
            </dl>
            <RouterLink :to="companyPath + '/' + item.path" :aria-label="`Enter ${item.path} balances`" class="ui-button ui-button-outline ui-button-sm">Enter balances</RouterLink>
          </section>
        </div>
        <section v-if="bankStatus.length" class="ui-card min-w-0 p-4">
          <h2 class="font-semibold">Bank accounts</h2>
          <p class="my-2 text-sm text-muted-foreground">Use the first reconciliation balance below as the beginning balance on each account’s first reconciliation.</p>
          <div class="overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted"><tr><th>Account</th><th class="text-right">Book balance (target)</th><th class="text-right">Outstanding checks</th><th class="text-right">Deposits in transit</th><th class="text-right">First reconciliation balance</th></tr></thead>
            <tbody><tr v-for="bank in bankStatus" :key="bank.id">
              <td>{{ bank.name }}</td>
              <td class="text-right font-mono whitespace-nowrap">{{ formatCents(bank.debit_cents - bank.credit_cents) }}</td>
              <td class="text-right font-mono whitespace-nowrap">{{ formatCents(bank.cheques_cents) }}</td>
              <td class="text-right font-mono whitespace-nowrap">{{ formatCents(bank.deposits_cents) }}</td>
              <td class="text-right font-mono whitespace-nowrap">{{ formatCents(bank.debit_cents - bank.credit_cents + bank.cheques_cents - bank.deposits_cents) }}</td>
            </tr></tbody>
          </table>
          </div>
        </section>
        <div class="grid gap-3 sm:grid-cols-3">
          <RouterLink :to="`/${slug}/inventory`" class="text-primary underline">Stock on hand</RouterLink>
          <RouterLink :to="`/${slug}/accounting/assets`" class="text-primary underline">Fixed assets</RouterLink>
          <div v-if="workspace.payroll">
            <h2 class="font-semibold">Payroll year-to-date</h2>
            <p>{{ workspace.payroll.with_opening }} of {{ workspace.payroll.total }} employees have opening figures.</p>
            <RouterLink :to="`/${slug}/payroll/employees`" class="text-primary underline">Employee setup</RouterLink>
          </div>
        </div>
      </div>

      <template v-else-if="tab.path === 'trial-balance'">
        <div class="ui-card min-w-0 overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted"><tr><th>Account</th><th>Debit target</th><th>Credit target</th><th>Posted</th><th>Variance</th><th v-if="!workspace.finalized">Actions</th></tr></thead>
            <tbody><tr v-for="account in targets" :key="account.id">
              <td>{{ account.code }} · {{ account.name }}
                <small v-if="['accounts_receivable', 'accounts_payable', 'inventory'].includes(account.subtype)" class="block text-muted-foreground">Posted from the subledger</small>
                <small v-else-if="account.currency !== homeCurrency" class="block text-muted-foreground">Post a journal in {{ account.currency }}</small>
              </td>
              <td>{{ formatCents(account.debit_cents) }}</td><td>{{ formatCents(account.credit_cents) }}</td>
              <td>{{ formatCents(account.actual_cents) }}</td><td>{{ formatCents(account.debit_cents - account.credit_cents - account.actual_cents) }}</td>
              <td v-if="!workspace.finalized" class="space-x-2 wrap-anywhere">
                <button :disabled="busy" @click="editTarget(account)">Edit</button>
                <button :disabled="busy" @click="save({ action: 'remove', id: account.id })">Remove</button>
              </td>
            </tr></tbody>
            <tfoot><tr><th>Totals</th><td>{{ formatCents(total('debit_cents')) }}</td><td>{{ formatCents(total('credit_cents')) }}</td>
              <td colspan="3">Draft difference {{ formatCents(total('debit_cents') - total('credit_cents')) }}</td></tr></tfoot>
          </table>
        </div>
        <form v-if="!workspace.finalized" class="my-4 flex flex-wrap items-end gap-3" @submit.prevent="saveTarget">
          <label class="grid gap-1">Account
            <select v-model.number="targetEdit.id" required>
              <option :value="0" disabled>Choose account</option>
              <option v-for="account in workspace.accounts" :key="account.id" :value="account.id">{{ account.code }} · {{ account.name }}</option>
            </select>
          </label>
          <label class="grid gap-1">Debit <input v-model="targetEdit.debit" inputmode="decimal" @input="targetEdit.credit = ''" /></label>
          <label class="grid gap-1">Credit <input v-model="targetEdit.credit" inputmode="decimal" @input="targetEdit.debit = ''" /></label>
          <button :disabled="busy || !targetEdit.id">Save target</button>
        </form>
      </template>

      <template v-else-if="tab.path === 'receivables' || tab.path === 'payables'">
        <label class="mb-3 block text-sm">Search contacts <input v-model="search" type="search" /></label>
        <p v-if="!contacts.length">No matching contacts.</p>
        <div v-else class="ui-card min-w-0 overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted"><tr><th>Contact</th><th>Currency</th><th>Opening balance</th><th>Document number</th><th v-if="!workspace.finalized">Actions</th></tr></thead>
            <tbody><tr v-for="contact in contacts" :key="contact.id">
              <td>{{ contact.name }}</td><td>{{ contact.currency }}</td>
              <td><input v-model="contactDrafts[contact.id].amount" :aria-label="`Opening balance for ${contact.name}`" inputmode="decimal" :disabled="workspace.finalized" /></td>
              <td><input v-model="contactDrafts[contact.id].number" :aria-label="`Document number for ${contact.name}`" maxlength="40" :disabled="workspace.finalized" /></td>
              <td v-if="!workspace.finalized"><button :disabled="busy" @click="saveContact(contact.id)">Save</button></td>
            </tr></tbody>
          </table>
        </div>
      </template>

      <template v-else>
        <div v-if="items.length" class="ui-card min-w-0 overflow-x-auto">
          <table class="ui-table">
            <thead class="bg-muted"><tr><th>Date</th><th>Number</th><th>Bank</th><th>{{ cheque ? 'Payee' : 'Description' }}</th><th>Amount</th><th v-if="!workspace.finalized">Actions</th></tr></thead>
            <tbody><tr v-for="item in items" :key="item.id">
              <td>{{ item.date }}</td><td>{{ item.number }}</td><td>{{ accountsByID.get(item.bank_id)?.name }}</td>
              <td>{{ item.name }}</td><td>{{ formatCents(item.amount_cents) }}</td>
              <td v-if="!workspace.finalized" class="space-x-2 wrap-anywhere">
                <button :disabled="busy" @click="editItem(item)">Edit</button><button :disabled="busy" @click="removeItem(item)">Void</button>
              </td>
            </tr></tbody>
          </table>
        </div>
        <p v-else>{{ cheque ? 'No outstanding checks.' : 'No deposits in transit.' }}</p>
        <button v-if="!workspace.finalized && !itemEdit" class="ui-button ui-button-primary mt-4" :disabled="busy" @click="editItem()">Add {{ cheque ? 'check' : 'deposit' }}</button>
        <UiModal
          v-if="itemEdit && !workspace.finalized"
          open
          :label="(itemEdit.id ? 'Edit ' : 'Add ') + (cheque ? 'outstanding check' : 'deposit in transit')"
          class="max-w-lg"
          @close="closeItem"
        >
          <form class="grid gap-3 p-5 text-sm" @submit.prevent="saveItem">
            <h2 class="text-lg font-semibold">{{ itemEdit.id ? 'Edit' : 'Add' }} {{ cheque ? 'outstanding check' : 'deposit in transit' }}</h2>
            <Notice v-if="error" kind="error" :message="error" />
            <div v-if="lock.blocked.value" role="alert">{{ lock.message.value }}
              <button type="button" @click="lock.takeOver(slug, tab.path, itemEdit.record_id)">Take over edit</button>
            </div>
            <label class="grid gap-1">Bank account <select class="ui-field" v-model.number="itemEdit.bank_id" required :disabled="Boolean(itemEdit.id)">
              <option :value="0" disabled>Choose bank</option>
              <option v-for="bank in banks" :key="bank.id" :value="bank.id">{{ bank.code }} · {{ bank.name }}</option>
            </select></label>
            <label class="grid gap-1">Date <input class="ui-field" v-model="itemEdit.date" type="date" required /></label>
            <label v-if="cheque" class="grid gap-1">Check number <input class="ui-field" v-model="itemEdit.number" maxlength="50" required /></label>
            <label class="grid gap-1">{{ cheque ? 'Payee' : 'Description' }} <input class="ui-field" v-model="itemEdit.name" maxlength="255" :required="cheque" /></label>
            <label class="grid gap-1">Amount <input class="ui-field" v-model="itemEdit.amount" inputmode="decimal" required /></label>
            <label class="grid gap-1">Memo <input class="ui-field" v-model="itemEdit.memo" maxlength="255" /></label>
            <div class="flex gap-2"><button class="ui-button ui-button-primary" :disabled="busy || lock.blocked.value || !itemEdit.bank_id">Save</button>
              <button type="button" class="ui-button ui-button-ghost" @click="closeItem">Cancel</button></div>
          </form>
        </UiModal>
      </template>

      <section class="mt-6 border-t pt-4">
        <h2 v-if="!workspace.finalized" class="mb-2 font-semibold">CSV import</h2>
        <label v-if="!tab.path" class="mr-2">Import type <select v-model="importStep" @change="preview = undefined">
          <option value="" disabled>Choose import type</option><option value="inventory">Inventory</option><option value="fixed_assets">Fixed assets</option>
        </select></label>
        <button v-if="importStep" :disabled="busy" @click="downloadTemplate">Download CSV template</button>
        <div v-if="importStep && !workspace.finalized" class="mt-3 flex flex-wrap items-center gap-2">
          <input aria-label="CSV file" type="file" accept=".csv,text/csv" @change="file = ($event.target as HTMLInputElement).files?.[0]; preview = undefined" />
          <button :disabled="!file || busy" @click="loadImport(false)">Preview CSV</button>
          <button v-if="preview && !preview.errors.length" :disabled="!file || busy" @click="loadImport(true)">Import rows</button>
        </div>
        <template v-if="preview">
          <ul v-if="preview.errors.length" class="mt-3 list-inside list-disc text-sm" role="alert">
            <li v-for="(issue, i) in preview.errors" :key="i">{{ issue.row ? `Row ${issue.row}: ` : '' }}{{ issue.message }}</li>
          </ul>
          <ul v-if="preview.rows.length" class="mt-3 list-inside list-disc text-sm">
            <li v-for="(row, i) in preview.rows" :key="i">{{ row.name }} · {{ identifierLabel(row.action) }} · {{ formatCents(row.amount_cents) }}</li>
          </ul>
        </template>
      </section>
    </template>
  </AppShell>
</template>

<style scoped>
input:not(.ui-field), select:not(.ui-field), button:not(.ui-button) { border: 1px solid var(--border); border-radius: 0.375rem; padding: 0.375rem 0.625rem; }
input, select { max-width: 100%; }
button:disabled { opacity: 0.5; }
</style>
