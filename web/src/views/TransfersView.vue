<script setup lang="ts">
import { documentStatusLabel } from '@/format'
import { formAccountOptions, type FormAccountOption } from '@/reference/api'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  formatCents,
  parseDecimalToCents,
  todayDateString,
  type AccountingApi,
} from '@/accounting/api'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import UiBadge from '@/components/ui/UiBadge.vue'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  ReportsApiError,
  reportsApi,
  type ReportsApi,
  type TransferSummary,
  type TransferWritePayload,
} from '@/reports/api'

const props = defineProps<{
  api?: ReportsApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
  locks?: EditLocksApi
}>()

const api = props.api ?? reportsApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const buttonClass = 'rounded-md border border-border bg-card px-3 py-2 text-sm font-medium disabled:opacity-60'
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

const accounts = ref<FormAccountOption[]>([])
const transfers = ref<TransferSummary[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const formOpen = ref(false)
const editing = ref<TransferSummary | null>(null)
const formFrom = ref<number | null>(null)
const formTo = ref<number | null>(null)
const formNumber = ref('')
const formDate = ref(todayDateString())
const formAmount = ref('')
const formToAmount = ref('')
const formMemo = ref('')
const formError = ref('')
const homeCurrency = ref('')
const detail = ref<TransferSummary | null>(null)
const mode = computed(() => String(route.name))
const showMode = computed(() => mode.value === 'banking-transfers-show')
const formMode = computed(
  () => mode.value === 'banking-transfers-create' || mode.value === 'banking-transfers-edit',
)

const lock = useServerEditLock({
  locks: props.locks,
  onError: (err) => {
    errorText.value = err instanceof Error ? err.message : t('transfersUnexpectedError')
  },
})

const transferAccounts = computed(() =>
  accounts.value
    .filter((account) => account.id === formFrom.value || account.id === formTo.value || (account.active && (
      account.subtype === 'bank' ||
      account.subtype === 'credit_card' ||
      (account.use_in_transfers && account.subtype !== 'accounts_receivable' && account.subtype !== 'accounts_payable')
    )))
    .sort((a, b) => a.code.localeCompare(b.code, undefined, { numeric: true }) || a.id - b.id),
)

function accountCurrency(id: number | null): string {
  const account = accounts.value.find((row) => row.id === id)
  const code = (account?.currency_code ?? '').trim().toUpperCase()
  if (code) return code
  return (homeCurrency.value || 'USD').toUpperCase()
}

const fromCurrency = computed(() => accountCurrency(formFrom.value))
const toCurrency = computed(() => accountCurrency(formTo.value))
const isCrossCurrency = computed(() => fromCurrency.value !== toCurrency.value)

function accountLabel(account: FormAccountOption): string {
  return `${account.code} — ${account.name}`
}

function savedAccountLabel(id: number, label?: string): string | number {
  if (label) return label
  const account = accounts.value.find((row) => row.id === id)
  return account ? accountLabel(account) : id
}

function savedAmount(cents: number, code?: string): string {
  return `${formatCents(cents)} ${code || homeCurrency.value || 'USD'}`
}

function describe(err: unknown): string {
  if (err instanceof ReportsApiError) {
    return err.message || t('transfersUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('transfersUnexpectedError')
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

function applyTransferSearch(): void {
  listPage.value = 1
  void router.replace({ query: {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  } })
  void load()
}

function changeTransferPage(page: number): void {
  listPage.value = Math.max(1, page)
  void router.replace({ query: {
    ...(search.value.trim() ? { q: search.value.trim() } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  } })
  void load()
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const [page, accountList] = await Promise.all([
      api.listTransfers(slug.value, { q: search.value.trim() || undefined, page: listPage.value, per_page: 25 }),
      (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'transfers', route.params.id)),
    ])
    transfers.value = page.items
    listMeta.value = page.meta ?? null
    accounts.value = accountList
    homeCurrency.value =
      (company.value as unknown as { currency_code?: string } | undefined)?.currency_code || 'USD'
    if (showMode.value) {
      const id = Number(route.params.id)
      if (Number.isSafeInteger(id) && id > 0) {
        detail.value = await api.getTransfer(slug.value, id)
      }
    }
    if (formMode.value) {
      const id = Number(route.params.id)
      if (mode.value === 'banking-transfers-edit' && Number.isSafeInteger(id) && id > 0) {
        const record = await api.getTransfer(slug.value, id)
        await openEdit(record)
      } else if (mode.value === 'banking-transfers-create') {
        await openCreate()
      }
    }
  } catch (err) {
    loadError.value = describe(err)
  } finally {
    loading.value = false
  }
}

function resetForm(): void {
  editing.value = null
  formFrom.value = transferAccounts.value[0]?.id ?? null
  formTo.value = transferAccounts.value[1]?.id ?? transferAccounts.value[0]?.id ?? null
  formNumber.value = ''
  formDate.value = todayDateString()
  formAmount.value = ''
  formToAmount.value = ''
  formMemo.value = ''
  formError.value = ''
}

async function openCreate(): Promise<void> {
  await lock.release()
  resetForm()
  formOpen.value = true
}

async function openEdit(transfer: TransferSummary): Promise<void> {
  const claimed = await lock.begin(slug.value, 'transfers', transfer.record_id ?? '')
  if (!claimed) {
    return
  }
  editing.value = transfer
  formFrom.value = transfer.from_account_id
  formTo.value = transfer.to_account_id
  formNumber.value = transfer.transfer_no
  formDate.value = transfer.transfer_date
  formAmount.value = (transfer.from_amount_cents / 100).toFixed(2)
  formToAmount.value = (transfer.to_amount_cents / 100).toFixed(2)
  formMemo.value = transfer.memo
  formError.value = ''
  formOpen.value = true
}

async function closeForm(): Promise<void> {
  formOpen.value = false
  editing.value = null
  await lock.release()
  if (formMode.value) {
    await router.push({ name: 'banking-transfers', params: { company: slug.value } })
  }
}

function buildPayload(): TransferWritePayload | null {
  formError.value = ''
  const amount = parseDecimalToCents(formAmount.value)
  if (!formFrom.value || !formTo.value || formFrom.value === formTo.value) {
    formError.value = t('transfersRequiredAccounts')
    return null
  }
  if (amount === null || amount <= 0) {
    formError.value = t('transfersRequiredAmount')
    return null
  }
  if (!/^\d{4}-\d{2}-\d{2}$/.test(formDate.value.trim())) {
    formError.value = t('transfersRequiredDate')
    return null
  }
  let toAmount = amount
  if (isCrossCurrency.value) {
    const parsed = parseDecimalToCents(formToAmount.value)
    if (parsed === null || parsed <= 0) {
      formError.value = t('transfersRequiredToAmount')
      return null
    }
    toAmount = parsed
  }
  const payload: TransferWritePayload = {
    from_account_id: formFrom.value,
    to_account_id: formTo.value,
    transfer_date: formDate.value.trim(),
    from_amount_cents: amount,
    to_amount_cents: toAmount,
    memo: formMemo.value.trim(),
  }
  if (formNumber.value.trim()) {
    payload.transfer_no = formNumber.value.trim()
  }
  return payload
}

async function save(post = false): Promise<void> {
  if (loading.value || loadError.value) return
  const payload = buildPayload()
  if (!payload) {
    return
  }
  const current = editing.value
  await perform(async () => {
    const result = current
      ? await api.updateTransfer(slug.value, current.id, payload, lock.credentials.value)
      : await api.createTransfer(slug.value, payload)
    statusText.value = t('transfersSaved', { no: result.transfer_no })
    if (post) {
      await api.runTransferAction(slug.value, result.id, 'post', lock.credentials.value)
      statusText.value = t('transfersPosted', { no: result.transfer_no })
    }
    await closeForm()
    await load()
  })
}

async function withLease(transfer: TransferSummary, run: () => Promise<void>): Promise<void> {
  const claimed = await lock.begin(slug.value, 'transfers', transfer.record_id ?? '')
  if (!claimed) {
    return
  }
  try {
    await run()
  } finally {
    await lock.release()
  }
}

async function postTransfer(transfer: TransferSummary): Promise<void> {
  await withLease(transfer, async () => {
    await perform(async () => {
      await api.runTransferAction(slug.value, transfer.id, 'post', lock.credentials.value)
      statusText.value = t('transfersPosted', { no: transfer.transfer_no })
      await load()
    })
  })
}

async function voidTransfer(transfer: TransferSummary): Promise<void> {
  await withLease(transfer, async () => {
    await perform(async () => {
      await api.runTransferAction(slug.value, transfer.id, 'void', lock.credentials.value)
      statusText.value = t('transfersVoided', { no: transfer.transfer_no })
      await load()
    })
  })
}

watch(
  () => route.fullPath,
  () => {
    void load()
  },
)

onMounted(load)
</script>

<template>
  <AppShell>
    <RouterLink v-if="showMode || formMode" :to="{ name: 'banking-transfers', params: { company: slug } }" class="text-sm text-muted-foreground hover:underline">← Transfers</RouterLink>
    <p v-else-if="company" class="text-sm text-muted-foreground">{{ company.name }}</p>
    <div class="mt-2 flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-2xl leading-tight font-semibold tracking-tight">{{ showMode && detail ? 'Transfer ' + detail.transfer_no : formMode ? (editing ? 'Edit transfer' : t('transfersNew')) : t('transfersTitle') }}</h1>
        <p v-if="!formMode && !showMode" class="text-sm text-muted-foreground">Move money between bank and cash accounts.</p>
      </div>
      <button
        v-if="!formMode && !showMode"
        type="button"
        data-testid="new-transfer"
        class="ui-button ui-button-primary"
        @click="openCreate"
      >
        {{ t('transfersNew') }}
      </button>
    </div>

    <Notice v-if="loadError" kind="error" :message="loadError" class="mt-4" />
    <Notice v-if="errorText" kind="error" :message="errorText" class="mt-4" />
    <Notice v-if="statusText" kind="status" :message="statusText" class="mt-4" />
    <Notice
      v-if="lock.blocked.value"
      kind="error"
      :message="lock.message.value || t('editLockExpired')"
      class="mt-4"
    />

    <form
      v-if="formOpen"
      class="mt-6 space-y-5"
      data-testid="transfer-form"
      @submit.prevent="save(false)"
    >

      <div class="mt-4 grid gap-3 sm:grid-cols-2">
        <label class="text-sm font-medium">
          {{ t('transfersFrom') }}
          <select
            v-model.number="formFrom"
            data-testid="transfer-from"
            class="ui-field mt-1 px-3 py-2"
          >
            <option v-for="account in transferAccounts" :key="account.id" :value="account.id">
              {{ accountLabel(account) }}
            </option>
          </select>
        </label>
        <label class="text-sm font-medium">
          {{ t('transfersTo') }}
          <select
            v-model.number="formTo"
            data-testid="transfer-to"
            class="ui-field mt-1 px-3 py-2"
          >
            <option v-for="account in transferAccounts" :key="account.id" :value="account.id">
              {{ accountLabel(account) }}
            </option>
          </select>
        </label>
        <label class="text-sm font-medium">
          {{ t('transfersDate') }}
          <input
            v-model="formDate"
            data-testid="transfer-date"
            class="ui-field mt-1 px-3 py-2"
            type="date"
          />
        </label>
        <label class="text-sm font-medium">
          {{ t('transfersNumber') }}
          <input
            v-model="formNumber"
            data-testid="transfer-number"
            class="ui-field mt-1 px-3 py-2"
            type="text"
          />
        </label>
      </div>
      <div class="grid gap-4 sm:grid-cols-2">
        <label class="text-sm font-medium">
          {{ isCrossCurrency ? `Amount sent (${fromCurrency})` : t('transfersAmount') }}
          <input
            v-model="formAmount"
            data-testid="transfer-amount"
            class="ui-field mt-1 px-3 py-2 text-right font-mono"
            type="text"
            inputmode="decimal"
          />
        </label>
        <label v-if="isCrossCurrency" class="text-sm font-medium">
          Amount received ({{ toCurrency }})
          <input
            v-model="formToAmount"
            data-testid="transfer-to-amount"
            class="ui-field mt-1 px-3 py-2 text-right font-mono"
            type="text"
            inputmode="decimal"
          />
        </label>
      </div>
      <p v-if="isCrossCurrency" class="ui-card bg-muted p-3 text-sm text-muted-foreground">
        This is a cross-currency transfer. Any difference in home-currency value posts to Exchange Gain or Loss.
      </p>
      <label class="block text-sm font-medium">
        {{ t('transfersMemo') }}
        <input
          v-model="formMemo"
          data-testid="transfer-memo"
          class="ui-field mt-1 px-3 py-2"
          type="text"
        />
      </label>
      <p v-if="formError" class="mt-3 text-sm text-destructive" data-testid="transfer-form-error">{{ formError }}</p>
      <div class="flex flex-wrap justify-end gap-2">
        <button
          type="submit"
          data-testid="save-transfer"
          class="ui-button ui-button-outline"
          :disabled="busy || lock.blocked.value"
        >
          {{ t('transfersSave') }}
        </button>
        <button
          type="button"
          data-testid="post-transfer-submit"
          class="ui-button ui-button-primary"
          :disabled="busy || lock.blocked.value"
          @click="save(true)"
        >
          {{ t('transfersPost') }}
        </button>
        <button
          type="button"
          class="ui-button ui-button-outline"
          @click="closeForm"
        >
          {{ t('bankingCancel') }}
        </button>
      </div>
    </form>

    <section v-if="!loading && showMode && detail" class="mt-6 space-y-4" data-testid="transfer-detail">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <p class="text-sm text-muted-foreground">{{ detail.transfer_date }} · {{ savedAccountLabel(detail.from_account_id, detail.from_account_label) }} → {{ savedAccountLabel(detail.to_account_id, detail.to_account_label) }}</p>
          <div class="mt-2 flex items-center gap-2">
            <UiBadge :tone="detail.status === 'posted' ? 'positive' : detail.status === 'draft' ? 'warning' : 'neutral'">{{ documentStatusLabel(detail.status) }}</UiBadge>
            <RouterLink v-if="detail.journal_entry_id" :to="`/${slug}/accounting/journal-entries/${detail.journal_entry_id}`" class="text-sm underline">GL entry</RouterLink>
          </div>
        </div>
        <div class="flex flex-wrap justify-end gap-2">
          <button v-if="detail.status === 'draft'" type="button" :class="buttonClass" :disabled="busy" @click="openEdit(detail)">{{ t('transfersEdit') }}</button>
          <button v-if="detail.status === 'draft'" type="button" :class="buttonClass" :disabled="busy" @click="postTransfer(detail)">{{ t('transfersPost') }}</button>
          <button v-if="detail.status === 'posted'" type="button" :class="buttonClass" :disabled="busy" @click="voidTransfer(detail)">{{ t('transfersVoid') }}</button>
        </div>
      </div>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table" aria-label="Transfer amounts">
          <tbody>
            <tr>
              <th scope="row" class="text-muted-foreground">{{ t('transfersFrom') }}</th>
              <td class="text-right wrap-anywhere">{{ savedAccountLabel(detail.from_account_id, detail.from_account_label) }}</td>
              <td class="text-right font-mono whitespace-nowrap">{{ savedAmount(detail.from_amount_cents, detail.from_currency_code) }}</td>
            </tr>
            <tr>
              <th scope="row" class="text-muted-foreground">{{ t('transfersTo') }}</th>
              <td class="text-right wrap-anywhere">{{ savedAccountLabel(detail.to_account_id, detail.to_account_label) }}</td>
              <td class="text-right font-mono whitespace-nowrap">{{ savedAmount(detail.to_amount_cents, detail.to_currency_code) }}</td>
            </tr>
            <tr v-if="detail.has_home_amount_cents && detail.from_currency_code !== detail.to_currency_code">
              <th scope="row" class="text-muted-foreground">Home value</th>
              <td></td>
              <td class="text-right font-mono whitespace-nowrap">{{ savedAmount(detail.home_amount_cents ?? 0, detail.home_currency_code) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="detail.memo" class="text-sm text-muted-foreground">{{ detail.memo }}</p>
    </section>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('transfersLoading') }}</p>
    <template v-if="!showMode && !formMode">
      <form class="mt-6 flex flex-col gap-2 sm:flex-row" @submit.prevent="applyTransferSearch">
        <input v-model="search" type="search" data-testid="transfer-search" placeholder="Search transfer #…" class="ui-field max-w-md px-3 py-2 text-sm" />
        <button type="submit" class="ui-button ui-button-outline">Search</button>
      </form>
    </template>

    <div v-if="!showMode && !formMode && transfers.length" class="mt-4 space-y-3 lg:hidden">
      <RouterLink
        v-for="transfer in transfers"
        :key="transfer.id"
        :to="{ name: 'banking-transfers-show', params: { company: slug, id: String(transfer.id) } }"
        class="ui-card block p-4 hover:bg-muted"
      >
        <div class="flex items-start justify-between gap-3">
          <span class="font-mono font-semibold">{{ transfer.transfer_no }}</span>
          <UiBadge :tone="transfer.status === 'posted' ? 'positive' : transfer.status === 'draft' ? 'warning' : 'neutral'">{{ documentStatusLabel(transfer.status) }}</UiBadge>
        </div>
        <p class="mt-1 text-sm text-muted-foreground wrap-anywhere">{{ savedAccountLabel(transfer.from_account_id, transfer.from_account_label) }} → {{ savedAccountLabel(transfer.to_account_id, transfer.to_account_label) }}</p>
        <div class="mt-3 flex flex-wrap items-end justify-between gap-2">
          <span class="text-xs text-muted-foreground">{{ transfer.transfer_date }}</span>
          <span class="font-mono font-semibold tabular-nums">{{ savedAmount(transfer.from_amount_cents, transfer.from_currency_code) }}</span>
        </div>
      </RouterLink>
    </div>
    <div v-if="!showMode && !formMode" class="ui-card mt-4 min-w-0 overflow-x-auto" :class="{ 'hidden lg:block': transfers.length }" data-testid="transfer-table">
      <table class="ui-table">
        <thead class="bg-muted">
          <tr>
            <th class="px-3 py-2 font-medium">{{ t('transfersDate') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('transfersNumber') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('transfersFrom') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('transfersTo') }}</th>
            <th class="px-3 py-2 text-right font-medium">{{ t('transfersAmount') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('transfersStatus') }}</th>
            <th class="px-3 py-2"></th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!transfers.length">
            <td colspan="7" class="px-3 py-6 text-center text-muted-foreground wrap-anywhere">{{ t('transfersEmpty') }}</td>
          </tr>
          <tr v-for="transfer in transfers" :key="transfer.id" class="border-t border-border">
            <td class="whitespace-nowrap">{{ transfer.transfer_date }}</td>
            <td class="px-3 py-2 font-mono wrap-anywhere">
              <RouterLink :to="{ name: 'banking-transfers-show', params: { company: slug, id: String(transfer.id) } }" class="inline-block max-w-40 truncate align-bottom underline" :title="transfer.transfer_no">
                {{ transfer.transfer_no }}
              </RouterLink>
            </td>
            <td class="px-3 py-2 wrap-anywhere">
              {{ savedAccountLabel(transfer.from_account_id, transfer.from_account_label) }}
            </td>
            <td class="px-3 py-2 wrap-anywhere">
              {{ savedAccountLabel(transfer.to_account_id, transfer.to_account_label) }}
              <div v-if="transfer.from_currency_code !== transfer.to_currency_code" class="font-mono text-xs tabular-nums">
                {{ savedAmount(transfer.to_amount_cents, transfer.to_currency_code) }}
              </div>
            </td>
            <td class="text-right font-mono whitespace-nowrap tabular-nums">{{ savedAmount(transfer.from_amount_cents, transfer.from_currency_code) }}</td>
            <td><UiBadge :tone="transfer.status === 'posted' ? 'positive' : transfer.status === 'draft' ? 'warning' : 'neutral'">{{ documentStatusLabel(transfer.status) }}</UiBadge></td>
            <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
              <button
                v-if="transfer.status === 'draft'"
                type="button"
                class="mr-2 text-sm underline-offset-2 hover:underline"
                :data-testid="`edit-transfer-${transfer.id}`"
                @click="openEdit(transfer)"
              >
                {{ t('transfersEdit') }}
              </button>
              <button
                v-if="transfer.status === 'draft'"
                type="button"
                class="mr-2 text-sm underline-offset-2 hover:underline"
                :data-testid="`post-transfer-${transfer.id}`"
                @click="postTransfer(transfer)"
              >
                {{ t('transfersPost') }}
              </button>
              <button
                v-if="transfer.status === 'posted'"
                type="button"
                class="text-sm underline-offset-2 hover:underline"
                :data-testid="`void-transfer-${transfer.id}`"
                @click="voidTransfer(transfer)"
              >
                {{ t('transfersVoid') }}
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="!showMode && !formMode && listMeta && listMeta.total_pages > 1" class="mt-4 flex items-center justify-between gap-3 text-sm">
      <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page <= 1 || loading" @click="changeTransferPage(listMeta.page - 1)">Previous</button>
      <span class="text-muted-foreground">Page {{ listMeta.page }} of {{ listMeta.total_pages }}</span>
      <button type="button" class="ui-button ui-button-outline" :disabled="listMeta.page >= listMeta.total_pages || loading" @click="changeTransferPage(listMeta.page + 1)">Next</button>
    </div>
  </AppShell>
</template>
