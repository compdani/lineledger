<script setup lang="ts">
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import UiPagination from '@/components/ui/UiPagination.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import UiAccountCombo from '@/components/ui/UiAccountCombo'
import UiContactCombo from '@/components/ui/UiContactCombo'
import { comboOptions } from '@/components/ui/comboOptions'
import { documentStatusLabel, formatShortUSDate } from '@/format'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { centsToDecimalString, formatCents, parseDecimalToCents } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  NonprofitApiError,
  nonprofitApi,
  type Grant,
  type GrantOptions,
  type GrantPayload,
  type NonprofitApi,
} from '@/nonprofit/api'

const props = defineProps<{ api?: NonprofitApi; locks?: EditLocksApi }>()
const api = props.api ?? nonprofitApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const lock = useServerEditLock({ locks: props.locks })

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const isCreate = computed(() => route.name === 'grants-create')
const isEdit = computed(() => route.name === 'grants-edit')
const isShow = computed(() => route.name === 'grants-show')
const isForm = computed(() => isCreate.value || isEdit.value)
const routeID = computed(() => {
  const raw = route.params.grant
  const parsed = typeof raw === 'string' ? Number.parseInt(raw, 10) : Number.NaN
  return Number.isFinite(parsed) ? parsed : 0
})

const items = ref<Grant[]>([])
const options = ref<GrantOptions>()
const current = ref<Grant | null>(null)
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const status = ref('')
const query = ref(typeof route.query.q === 'string' ? route.query.q : '')
const listMeta = ref<{ page: number; per_page: number; total: number; total_pages: number } | null>(null)
const listPage = ref(
  typeof route.query.page === 'string' && Number.isInteger(Number(route.query.page)) && Number(route.query.page) > 0
    ? Number(route.query.page)
    : 1,
)
const filterStatus = ref(typeof route.query.status === 'string' ? route.query.status : '')
const form = ref({
  funder_contact_id: null as number | null,
  name: '',
  award: '',
  is_restricted: true,
  fund_id: null as number | null,
  period_start: '',
  period_end: '',
  receivable_on_award: false,
  deposit_to_account_id: null as number | null,
  deferred_account_id: null as number | null,
  revenue_account_id: null as number | null,
  recognition_method: 'manual',
  notes: '',
})
const recognizing = ref(false)
const recognition = ref({ amount: '', date: '', memo: '' })

function describe(err: unknown): string {
  if (err instanceof NonprofitApiError) {
    return err.status === 0 ? t('nonprofitNetworkError') : err.message || t('nonprofitUnexpectedError')
  }
  return err instanceof Error && err.message ? err.message : t('nonprofitUnexpectedError')
}

function hydrate(grant: Grant): void {
  current.value = grant
  form.value = {
    funder_contact_id: grant.funder_contact_id ?? null,
    name: grant.name,
    award: centsToDecimalString(grant.award_amount_cents),
    is_restricted: grant.is_restricted,
    fund_id: grant.fund_id ?? null,
    period_start: grant.period_start ?? '',
    period_end: grant.period_end ?? '',
    receivable_on_award: grant.receivable_on_award,
    deposit_to_account_id: grant.deposit_to_account_id ?? null,
    deferred_account_id: grant.deferred_account_id ?? null,
    revenue_account_id: grant.revenue_account_id ?? null,
    recognition_method: grant.recognition_method || 'manual',
    notes: grant.notes ?? '',
  }
}

function payload(): GrantPayload | null {
  const cents = parseDecimalToCents(form.value.award.trim())
  if (cents === null || cents <= 0) {
    error.value = t('grantsAwardRequired')
    return null
  }
  return {
    funder_contact_id: form.value.funder_contact_id,
    name: form.value.name,
    award_amount_cents: cents,
    is_restricted: form.value.is_restricted,
    fund_id: form.value.is_restricted ? form.value.fund_id : null,
    period_start: form.value.period_start,
    period_end: form.value.period_end,
    receivable_on_award: form.value.receivable_on_award,
    deposit_to_account_id: form.value.deposit_to_account_id,
    deferred_account_id: form.value.is_restricted ? form.value.deferred_account_id : null,
    revenue_account_id: form.value.revenue_account_id,
    recognition_method: form.value.recognition_method,
    notes: form.value.notes,
  }
}

function blankForm(): void {
  form.value = {
    funder_contact_id: null,
    name: '',
    award: '',
    is_restricted: true,
    fund_id: null,
    period_start: '',
    period_end: '',
    receivable_on_award: false,
    deposit_to_account_id: null,
    deferred_account_id: null,
    revenue_account_id: null,
    recognition_method: 'manual',
    notes: '',
  }
}

function syncGrantQuery(): void {
  void router.replace({ query: {
    ...(query.value.trim() ? { q: query.value.trim() } : {}),
    ...(filterStatus.value ? { status: filterStatus.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  } })
}

function applyGrantsFilters(): void {
  listPage.value = 1
  syncGrantQuery()
  void load()
}

function changeGrantsPage(page: number): void {
  listPage.value = Math.max(1, page)
  syncGrantQuery()
  void load()
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  status.value = ''
  try {
    options.value = await api.grants.options(slug.value)
    if (isCreate.value) {
      blankForm()
    } else if (isEdit.value) {
      const grant = await api.grants.get(slug.value, routeID.value)
      if (grant.status !== 'draft') {
        error.value = t('grantsOnlyDraftsEditable')
        return
      }
      hydrate(grant)
      await lock.begin(slug.value, 'grants', grant.record_id)
    } else if (isShow.value) {
      current.value = await api.grants.get(slug.value, routeID.value)
      await lock.begin(slug.value, 'grants', current.value.record_id)
    } else {
      const page = await api.grants.list(slug.value, { q: query.value, status: filterStatus.value, page: listPage.value })
      items.value = page.items
      listMeta.value = page.meta ?? null
    }
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  const body = payload()
  if (!body) return
  busy.value = true
  error.value = ''
  try {
    const saved = isEdit.value
      ? await api.grants.update(slug.value, routeID.value, body, lock.credentials.value)
      : await api.grants.create(slug.value, body)
    await router.push({ name: 'grants-show', params: { company: slug.value, grant: saved.id } })
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function postAward(): Promise<void> {
  if (!current.value) return
  busy.value = true
  error.value = ''
  try {
    current.value = await api.grants.post(slug.value, current.value.id, lock.credentials.value)
    status.value = t('grantsPosted')
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

function openRecognize(): void {
  if (!current.value) return
  recognition.value = {
    amount: centsToDecimalString(current.value.straight_line_amount_cents),
    date: options.value?.today ?? '',
    memo: '',
  }
  recognizing.value = true
}

async function recognize(): Promise<void> {
  if (!current.value) return
  const cents = parseDecimalToCents(recognition.value.amount.trim())
  if (cents === null || cents <= 0) {
    error.value = t('grantsRecognitionAmountRequired')
    return
  }
  busy.value = true
  error.value = ''
  try {
    current.value = await api.grants.recognize(
      slug.value,
      current.value.id,
      { amount_cents: cents, date: recognition.value.date, memo: recognition.value.memo },
      lock.credentials.value,
    )
    recognizing.value = false
    status.value = t('grantsRecognized')
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function voidGrant(): Promise<void> {
  if (!current.value) return
  if (typeof window !== 'undefined' && !window.confirm(t('grantsVoidConfirm'))) return
  busy.value = true
  error.value = ''
  try {
    current.value = await api.grants.void(slug.value, current.value.id, lock.credentials.value)
    status.value = t('grantsVoided')
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

watch(() => route.fullPath, () => void load())
onMounted(load)
onBeforeUnmount(() => void lock.release())
const { scheduleSearch, searchNow } = useSalesListSearch(applyGrantsFilters)
</script>

<template>
  <AppShell>
    <RouterLink v-if="isForm || isShow" :to="{ name: 'grants', params: { company: slug } }" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline"><UiIcon name="chevron-left" />{{ t('grantsTitle') }}</RouterLink>
    <UiPageHeader :title="isShow ? current?.grant_no || t('grantsTitle') : isEdit ? t('grantsEditTitle') : isForm ? t('grantsCreateTitle') : t('grantsTitle')" :description="!isForm && !isShow ? t('grantsIntro') : undefined">
      <RouterLink
        v-if="!isForm && !isShow"
        :to="{ name: 'grants-create', params: { company: slug } }"
        class="ui-button ui-button-primary"
        data-testid="grant-new"
      >
        {{ t('grantsNew') }}
      </RouterLink>
      <div v-if="isShow && current" class="flex flex-wrap items-center gap-2">
        <RouterLink
          v-if="current.status === 'draft'"
          :to="{ name: 'grants-edit', params: { company: slug, grant: current.id } }"
          class="ui-button ui-button-outline"
          data-testid="grant-edit"
        >
          {{ t('nonprofitEdit') }}
        </RouterLink>
        <button v-if="current.status === 'draft'" type="button" class="ui-button ui-button-primary" :disabled="busy || lock.blocked.value" data-testid="grant-post" @click="postAward">{{ t('grantsPost') }}</button>
        <button
          v-if="current.status !== 'draft' && current.status !== 'void' && options?.uses_deferral_method && current.is_restricted && current.deferred_balance_cents > 0"
          type="button"
          class="ui-button ui-button-primary"
          :disabled="busy || lock.blocked.value"
          data-testid="grant-recognize"
          @click="openRecognize"
        >
          {{ t('grantsRecognize') }}
        </button>
        <button v-if="current.status !== 'draft' && current.status !== 'void'" type="button" class="rounded-md border border-red-300 px-4 py-2 text-sm text-red-700" :disabled="busy || lock.blocked.value" data-testid="grant-void" @click="voidGrant">{{ t('grantsVoid') }}</button>
      </div>
    </UiPageHeader>

    <div class="mt-4 space-y-3">
      <Notice v-if="error" kind="error" :message="error" />
      <Notice v-if="status" kind="status" :message="status" />
      <Notice
        v-if="lock.blocked.value || lock.state.value === 'lost'"
        kind="error"
        :message="lock.message.value || t('editLockExpired')"
      />
    </div>

    <template v-if="!isForm && !isShow">
      <form class="mt-6 flex flex-wrap items-end gap-3" @submit.prevent="searchNow">
        <label class="text-sm">
          <span class="block font-medium">{{ t('nonprofitSearch') }}</span>
          <input v-model="query" type="search" placeholder="Grant # or name" class="mt-1 rounded-md border border-border bg-card px-3 py-2" data-testid="grant-search" @input="scheduleSearch" />
        </label>
        <label class="text-sm">
          <span class="block font-medium">{{ t('nonprofitStatus') }}</span>
          <select v-model="filterStatus" @change="searchNow" class="mt-1 rounded-md border border-border bg-card px-3 py-2" data-testid="grant-status">
            <option value="">{{ t('nonprofitAllStatuses') }}</option>
            <option value="draft">Draft</option>
            <option value="active">Active</option>
            <option value="completed">Completed</option>
            <option value="void">Void</option>
          </select>
        </label>
        <button type="submit" class="h-10 rounded-md border border-border px-4 text-sm" data-testid="grant-filter">{{ t('nonprofitApply') }}</button>
      </form>
      <div class="mt-4 ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('grantsNumber') }}</th>
              <th class="px-4 py-2 text-left">{{ t('grantsName') }}</th>
              <th class="px-4 py-2 text-left">{{ t('grantsFunder') }}</th>
              <th class="px-4 py-2 text-right">{{ t('grantsAward') }}</th>
              <th class="px-4 py-2 text-right">{{ t('grantsDeferred') }}</th>
              <th class="px-4 py-2 text-left">{{ t('nonprofitStatus') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="row in items" :key="row.id" data-testid="grant-row">
              <td class="px-4 py-2">
                <RouterLink :to="{ name: 'grants-show', params: { company: slug, grant: row.id } }" class="text-primary hover:underline whitespace-nowrap">{{ row.grant_no }}</RouterLink>
              </td>
              <td class="px-4 py-2">{{ row.name }}</td>
              <td class="px-4 py-2">{{ row.funder_name || '—' }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(row.award_amount_cents) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(row.deferred_balance_cents) }}</td>
              <td class="px-4 py-2"><UiBadge :tone="row.status === 'draft' ? 'neutral' : row.status === 'active' ? 'info' : row.status === 'completed' ? 'positive' : 'danger'">{{ documentStatusLabel(row.status) }}</UiBadge></td>
            </tr>
            <tr v-if="!loading && items.length === 0">
              <td colspan="6" class="px-4 py-6 text-center text-muted-foreground">{{ t('grantsEmpty') }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="loading"
        @change="changeGrantsPage"
      />
    </template>

    <form v-else-if="isForm" class="mt-6 max-w-2xl space-y-4" @submit.prevent="save" data-testid="grant-form">
      <label class="block text-sm">
        <span class="font-medium">{{ t('grantsName') }}</span>
        <input v-model="form.name" class="ui-field px-3 py-2" data-testid="grant-name" />
      </label>
      <div class="grid gap-4 sm:grid-cols-2">
        <label class="text-sm">
          <span class="font-medium">{{ t('grantsFunder') }}</span>
          <UiContactCombo v-model="form.funder_contact_id" class="ui-field px-3 py-2" data-testid="grant-funder"
            :options="comboOptions(options?.funders ?? [], (funder) => ({ value: funder.id, label: funder.display_name }), { value: null, label: t('grantsNoFunder') })" placeholder="Search contacts…"
          />
        </label>
        <label class="text-sm">
          <span class="font-medium">{{ t('grantsAward') }}</span>
          <input v-model="form.award" class="ui-field px-3 py-2 font-mono" placeholder="0.00" data-testid="grant-award" />
        </label>
      </div>
      <div class="grid gap-4 sm:grid-cols-2">
        <label class="text-sm">
          <span class="font-medium">{{ t('grantsPeriodStart') }}</span>
          <input v-model="form.period_start" type="date" class="ui-field px-3 py-2" data-testid="grant-period-start" />
        </label>
        <label class="text-sm">
          <span class="font-medium">{{ t('grantsPeriodEnd') }}</span>
          <input v-model="form.period_end" type="date" class="ui-field px-3 py-2" data-testid="grant-period-end" />
        </label>
      </div>
      <label class="block text-sm">
        <span class="font-medium">{{ t('grantsDepositAccount') }}</span>
        <UiAccountCombo v-model="form.deposit_to_account_id" class="ui-field px-3 py-2" data-testid="grant-deposit-account"
          :options="comboOptions(options?.asset_accounts ?? [], (account) => ({ value: account.id, label: `${account.code} — ${account.name}` }), { value: null, label: t('nonprofitSelectAccount') })" placeholder="Search accounts…"
        />
      </label>
      <label class="block text-sm">
        <span class="font-medium">{{ t('grantsRevenueAccount') }}</span>
        <UiAccountCombo v-model="form.revenue_account_id" class="ui-field px-3 py-2" data-testid="grant-revenue-account"
          :options="comboOptions(options?.income_accounts ?? [], (account) => ({ value: account.id, label: `${account.code} — ${account.name}` }), { value: null, label: t('grantsDefaultRevenue') })" placeholder="Search accounts…"
        />
      </label>
      <label class="flex items-center gap-2 text-sm">
        <input v-model="form.is_restricted" type="checkbox" data-testid="grant-restricted" />
        <span>{{ t('grantsRestricted') }}</span>
      </label>
      <div v-if="form.is_restricted" class="space-y-4 rounded-lg border border-border p-4">
        <label v-if="options?.tracks_funds" class="block text-sm">
          <span class="font-medium">{{ t('grantsFund') }}</span>
          <select v-model="form.fund_id" class="ui-field px-3 py-2" data-testid="grant-fund">
            <option :value="null">{{ t('grantsNoFund') }}</option>
            <option v-for="fund in options?.funds ?? []" :key="fund.id" :value="fund.id">{{ fund.name }}</option>
          </select>
        </label>
        <label v-if="options?.uses_deferral_method" class="block text-sm">
          <span class="font-medium">{{ t('grantsDeferredAccount') }}</span>
          <UiAccountCombo v-model="form.deferred_account_id" class="ui-field px-3 py-2" data-testid="grant-deferred-account"
            :options="comboOptions(options?.liability_accounts ?? [], (account) => ({ value: account.id, label: `${account.code} — ${account.name}` }), { value: null, label: t('grantsDefaultDeferred') })" placeholder="Search accounts…"
          />
        </label>
        <label v-if="options?.uses_deferral_method" class="block text-sm">
          <span class="font-medium">{{ t('grantsRecognitionMethod') }}</span>
          <select v-model="form.recognition_method" class="ui-field px-3 py-2" data-testid="grant-recognition-method">
            <option value="manual">{{ t('grantsManual') }}</option>
            <option value="straight_line">{{ t('grantsStraightLine') }}</option>
          </select>
        </label>
      </div>
      <label class="flex items-center gap-2 text-sm">
        <input v-model="form.receivable_on_award" type="checkbox" data-testid="grant-receivable" />
        <span>{{ t('grantsReceivable') }}<span class="block text-xs text-muted-foreground">The funder has committed but has yet to pay.</span></span>
      </label>
      <label class="block text-sm">
        <span class="font-medium">{{ t('nonprofitNotes') }}</span>
        <textarea v-model="form.notes" rows="2" class="ui-field px-3 py-2" data-testid="grant-notes" />
      </label>
      <div class="flex justify-end gap-2">
        <RouterLink :to="{ name: 'grants', params: { company: slug } }" class="ui-button ui-button-outline">{{ t('nonprofitCancel') }}</RouterLink>
        <button type="submit" class="rounded-md bg-primary px-4 py-2 text-sm text-primary-foreground disabled:opacity-50" :disabled="busy || lock.blocked.value" data-testid="grant-save">{{ t('grantsSave') }}</button>
      </div>
    </form>

    <section v-else-if="current" class="mt-6 max-w-3xl space-y-4" data-testid="grant-show">
      <div class="flex flex-wrap items-center gap-3">
        <UiBadge :tone="current.status === 'active' ? 'positive' : current.status === 'draft' ? 'warning' : 'neutral'" data-testid="grant-status">{{ documentStatusLabel(current.status) }}</UiBadge>
        <span v-if="current.is_restricted" class="rounded-full border border-amber-300 px-2 py-1 text-xs text-amber-700">{{ t('grantsRestricted') }}</span>
      </div>
      <p class="text-sm text-muted-foreground">{{ current.name }} · {{ current.funder_name || t('grantsNoFunder') }}</p>
      <dl class="grid grid-cols-2 gap-4 rounded-lg border border-border p-5 text-sm sm:grid-cols-4">
        <div><dt class="text-muted-foreground">{{ t('grantsAward') }}</dt><dd class="font-mono font-semibold" data-testid="grant-award-value">{{ formatCents(current.award_amount_cents) }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('grantsRecognizedLabel') }}</dt><dd class="font-mono" data-testid="grant-recognized">{{ formatCents(current.recognized_to_date_cents) }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('grantsDeferred') }}</dt><dd class="font-mono" data-testid="grant-deferred">{{ formatCents(current.deferred_balance_cents) }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('grantsPeriod') }}</dt><dd>{{ current.period_start || '—' }} – {{ current.period_end || '—' }}</dd></div>
      </dl>
      <RouterLink
        v-if="current.award_journal_entry_id"
        :to="{ name: 'accounting-journals', params: { company: slug, entry: current.award_journal_entry_id } }"
        class="text-sm text-primary hover:underline"
      >
        {{ t('grantsViewJournal', { id: current.award_journal_entry_id }) }}
      </RouterLink>


      <h2 class="mt-8 text-lg font-semibold">Revenue recognized</h2>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('grantsRecognitionDate') }}</th>
              <th class="px-4 py-2 text-left">Memo</th>
              <th class="px-4 py-2 text-right">{{ t('grantsAmount') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="row in current.recognitions.filter((item) => !item.voided_at)" :key="row.id" data-testid="grant-recognition-row">
              <td class="px-4 py-2 whitespace-nowrap">{{ formatShortUSDate(row.recognition_date) }}</td>
              <td class="px-4 py-2 text-muted-foreground">{{ row.memo || '—' }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(row.amount_cents) }}</td>
            </tr>
            <tr v-if="current.recognitions.filter((item) => !item.voided_at).length === 0">
              <td colspan="3" class="px-4 py-6 text-center text-muted-foreground">{{ t('grantsNoRecognitions') }}</td>
            </tr>
          </tbody>
        </table>
      </div>



      <UiModal v-if="recognizing" :open="true" :label="t('grantsRecognize')" class="max-w-md" @close="recognizing = false">
        <form class="space-y-4 p-5 sm:p-6" data-testid="grant-recognize-form" @submit.prevent="recognize">
        <h3 class="text-lg font-semibold">{{ t('grantsRecognizeTitle') }}</h3>
        <label class="block text-sm">
          <span class="font-medium">{{ t('grantsAmount') }}</span>
          <input v-model="recognition.amount" class="ui-field px-3 py-2 font-mono" data-testid="grant-recognize-amount" />
        </label>
        <label class="block text-sm">
          <span class="font-medium">{{ t('grantsRecognitionDate') }}</span>
          <input v-model="recognition.date" type="date" class="ui-field px-3 py-2" data-testid="grant-recognize-date" />
        </label>
        <label class="block text-sm">
          <span class="font-medium">{{ t('nonprofitNotes') }}</span>
          <input v-model="recognition.memo" class="ui-field px-3 py-2" data-testid="grant-recognize-memo" />
        </label>
        <div class="flex justify-end gap-2">
          <button type="button" class="ui-button ui-button-outline" @click="recognizing = false">{{ t('nonprofitCancel') }}</button>
          <button type="submit" class="rounded-md bg-primary px-4 py-2 text-sm text-primary-foreground" :disabled="busy" data-testid="grant-recognize-confirm">{{ t('grantsRecognize') }}</button>
        </div>
      </form>
      </UiModal>
    </section>
  </AppShell>
</template>
