<script setup lang="ts">
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import UiPagination from '@/components/ui/UiPagination.vue'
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
  type Donation,
  type DonationOptions,
  type DonationPayload,
  type NonprofitApi,
} from '@/nonprofit/api'

const props = defineProps<{ api?: NonprofitApi; locks?: EditLocksApi }>()
const api = props.api ?? nonprofitApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const lock = useServerEditLock({ locks: props.locks })

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const isCreate = computed(() => route.name === 'donations-create')
const isEdit = computed(() => route.name === 'donations-edit')
const isShow = computed(() => route.name === 'donations-show')
const isForm = computed(() => isCreate.value || isEdit.value)
const routeID = computed(() => {
  const raw = route.params.donation
  const parsed = typeof raw === 'string' ? Number.parseInt(raw, 10) : Number.NaN
  return Number.isFinite(parsed) ? parsed : 0
})

const items = ref<Donation[]>([])
const options = ref<DonationOptions>()
const current = ref<Donation | null>(null)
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
  contact_id: null as number | null,
  gift_type: 'cash',
  donation_date: '',
  amount: '',
  is_restricted: false,
  fund_id: null as number | null,
  restriction_note: '',
  deposit_to_account_id: null as number | null,
  revenue_account_id: null as number | null,
  deferred_account_id: null as number | null,
  notes: '',
})

function today(): string {
  return options.value?.today ?? ''
}

function describe(err: unknown): string {
  if (err instanceof NonprofitApiError) {
    return err.status === 0 ? t('nonprofitNetworkError') : err.message || t('nonprofitUnexpectedError')
  }
  return err instanceof Error && err.message ? err.message : t('nonprofitUnexpectedError')
}

function resetForm(): void {
  form.value = {
    contact_id: null,
    gift_type: 'cash',
    donation_date: today(),
    amount: '',
    is_restricted: false,
    fund_id: null,
    restriction_note: '',
    deposit_to_account_id: null,
    revenue_account_id: null,
    deferred_account_id: null,
    notes: '',
  }
}

function hydrate(donation: Donation): void {
  current.value = donation
  form.value = {
    contact_id: donation.contact_id ?? null,
    gift_type: donation.gift_type,
    donation_date: donation.donation_date,
    amount: centsToDecimalString(donation.amount_cents),
    is_restricted: donation.is_restricted,
    fund_id: donation.fund_id ?? null,
    restriction_note: donation.restriction_note ?? '',
    deposit_to_account_id: donation.deposit_to_account_id ?? null,
    revenue_account_id: donation.revenue_account_id ?? null,
    deferred_account_id: donation.deferred_account_id ?? null,
    notes: donation.notes ?? '',
  }
}

function payload(): DonationPayload | null {
  const cents = parseDecimalToCents(form.value.amount.trim())
  if (cents === null || cents <= 0) {
    error.value = t('donationsAmountRequired')
    return null
  }
  return {
    contact_id: form.value.contact_id,
    gift_type: form.value.gift_type,
    donation_date: form.value.donation_date,
    amount_cents: cents,
    is_restricted: form.value.is_restricted,
    fund_id: form.value.is_restricted ? form.value.fund_id : null,
    restriction_note: form.value.is_restricted ? form.value.restriction_note : '',
    deposit_to_account_id: form.value.deposit_to_account_id,
    revenue_account_id: form.value.revenue_account_id,
    deferred_account_id: form.value.is_restricted ? form.value.deferred_account_id : null,
    notes: form.value.notes,
  }
}

function syncDonationQuery(): void {
  void router.replace({ query: {
    ...(query.value.trim() ? { q: query.value.trim() } : {}),
    ...(filterStatus.value ? { status: filterStatus.value } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  } })
}

function applyDonationsFilters(): void {
  listPage.value = 1
  syncDonationQuery()
  void load()
}

function changeDonationsPage(page: number): void {
  listPage.value = Math.max(1, page)
  syncDonationQuery()
  void load()
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  status.value = ''
  try {
    options.value = await api.donations.options(slug.value)
    if (isCreate.value) {
      resetForm()
      if (options.value.deposit_accounts.length === 1) {
        form.value.deposit_to_account_id = options.value.deposit_accounts[0].id
      }
    } else if (isEdit.value) {
      const donation = await api.donations.get(slug.value, routeID.value)
      if (donation.status !== 'draft') {
        error.value = t('donationsOnlyDraftsEditable')
        return
      }
      hydrate(donation)
      await lock.begin(slug.value, 'donations', donation.record_id)
    } else if (isShow.value) {
      current.value = await api.donations.get(slug.value, routeID.value)
      await lock.begin(slug.value, 'donations', current.value.record_id)
    } else {
      const page = await api.donations.list(slug.value, { q: query.value, status: filterStatus.value, page: listPage.value })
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
      ? await api.donations.update(slug.value, routeID.value, body, lock.credentials.value)
      : await api.donations.create(slug.value, body)
    await router.push({ name: 'donations-show', params: { company: slug.value, donation: saved.id } })
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function post(): Promise<void> {
  if (!current.value) return
  busy.value = true
  error.value = ''
  try {
    current.value = await api.donations.post(slug.value, current.value.id, lock.credentials.value)
    status.value = t('donationsPosted')
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function voidDonation(): Promise<void> {
  if (!current.value) return
  if (typeof window !== 'undefined' && !window.confirm(t('donationsVoidConfirm'))) return
  busy.value = true
  error.value = ''
  try {
    current.value = await api.donations.void(slug.value, current.value.id, lock.credentials.value)
    status.value = t('donationsVoided')
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

watch(() => route.fullPath, () => void load())
onMounted(load)
onBeforeUnmount(() => void lock.release())
const { scheduleSearch, searchNow } = useSalesListSearch(applyDonationsFilters)
</script>

<template>
  <AppShell>
    <RouterLink v-if="isForm || isShow" :to="{ name: 'donations', params: { company: slug } }" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline"><UiIcon name="chevron-left" />{{ t('donationsTitle') }}</RouterLink>
    <UiPageHeader :title="isShow ? current?.donation_no || t('donationsTitle') : isEdit ? t('donationsEditTitle') : isForm ? t('donationsCreateTitle') : t('donationsTitle')" :description="!isForm && !isShow ? t('donationsIntro') : undefined">
      <RouterLink
        v-if="!isForm && !isShow"
        :to="{ name: 'donations-create', params: { company: slug } }"
        class="ui-button ui-button-primary"
        data-testid="donation-new"
      >
        {{ t('donationsNew') }}
      </RouterLink>
      <div v-if="isShow && current" class="flex flex-wrap items-center gap-2">
        <RouterLink
          v-if="current.status === 'draft'"
          :to="{ name: 'donations-edit', params: { company: slug, donation: current.id } }"
          class="ui-button ui-button-outline"
          data-testid="donation-edit"
        >
          {{ t('nonprofitEdit') }}
        </RouterLink>
        <button v-if="current.status === 'draft'" type="button" class="ui-button ui-button-primary" :disabled="busy || lock.blocked.value" data-testid="donation-post" @click="post">
          {{ t('donationsPost') }}
        </button>
        <button v-if="current.status === 'posted'" type="button" class="rounded-md border border-red-300 px-4 py-2 text-sm text-red-700" :disabled="busy || lock.blocked.value" data-testid="donation-void" @click="voidDonation">
          {{ t('donationsVoid') }}
        </button>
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
          <input v-model="query" type="search" placeholder="Donation # or donor" class="mt-1 rounded-md border border-border bg-card px-3 py-2" data-testid="donation-search" @input="scheduleSearch" />
        </label>
        <label class="text-sm">
          <span class="block font-medium">{{ t('nonprofitStatus') }}</span>
          <select v-model="filterStatus" @change="searchNow" class="mt-1 rounded-md border border-border bg-card px-3 py-2" data-testid="donation-status">
            <option value="">{{ t('nonprofitAllStatuses') }}</option>
            <option value="draft">Draft</option>
            <option value="posted">Posted</option>
            <option value="void">Void</option>
          </select>
        </label>
        <button type="submit" class="h-10 rounded-md border border-border px-4 text-sm" data-testid="donation-filter">{{ t('nonprofitApply') }}</button>
      </form>

      <div class="mt-4 ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('donationsNumber') }}</th>
              <th class="px-4 py-2 text-left">{{ t('donationsDonor') }}</th>
              <th class="px-4 py-2 text-left">{{ t('donationsDate') }}</th>
              <th class="px-4 py-2 text-right">{{ t('donationsAmount') }}</th>
              <th class="px-4 py-2 text-left">{{ t('donationsRestriction') }}</th>
              <th class="px-4 py-2 text-left">{{ t('nonprofitStatus') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="row in items" :key="row.id" data-testid="donation-row">
              <td class="px-4 py-2">
                <RouterLink :to="{ name: 'donations-show', params: { company: slug, donation: row.id } }" class="text-primary hover:underline whitespace-nowrap">
                  {{ row.donation_no }}
                </RouterLink>
              </td>
              <td class="px-4 py-2">{{ row.contact_name || t('donationsAnonymous') }}</td>
              <td class="px-4 py-2 whitespace-nowrap">{{ formatShortUSDate(row.donation_date) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(row.amount_cents) }}</td>
              <td class="px-4 py-2"><UiBadge v-if="row.is_restricted" tone="warning">{{ t('donationsRestricted') }}</UiBadge>
                <span v-else class="text-muted-foreground">{{ t('donationsUnrestricted') }}</span></td>
              <td class="px-4 py-2"><UiBadge :tone="row.status === 'draft' ? 'neutral' : row.status === 'posted' ? 'positive' : 'danger'">{{ documentStatusLabel(row.status) }}</UiBadge></td>
            </tr>
            <tr v-if="!loading && items.length === 0">
              <td colspan="6" class="px-4 py-6 text-center text-muted-foreground">{{ t('donationsEmpty') }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="loading"
        @change="changeDonationsPage"
      />
    </template>

    <form v-else-if="isForm" class="mt-6 max-w-2xl space-y-4" @submit.prevent="save" data-testid="donation-form">
      <label class="block text-sm">
        <span class="font-medium">{{ t('donationsDonor') }}</span>
        <UiContactCombo v-model="form.contact_id" class="ui-field px-3 py-2" data-testid="donation-contact"
          :options="comboOptions(options?.donors ?? [], (donor) => ({ value: donor.id, label: donor.display_name }), { value: null, label: t('donationsAnonymous') })" placeholder="Search contacts…"
        />
      </label>
      <div class="grid gap-4 sm:grid-cols-3">
        <label class="text-sm">
          <span class="font-medium">{{ t('donationsGiftType') }}</span>
          <select v-model="form.gift_type" class="ui-field px-3 py-2" data-testid="donation-gift-type">
            <option value="cash">Cash</option>
            <option value="in_kind">Gift in kind</option>
          </select>
        </label>
        <label class="text-sm">
          <span class="font-medium">{{ t('donationsDate') }}</span>
          <input v-model="form.donation_date" type="date" class="ui-field px-3 py-2" data-testid="donation-date" />
        </label>
        <label class="text-sm">
          <span class="font-medium">{{ t('donationsAmount') }}</span>
          <input v-model="form.amount" class="ui-field px-3 py-2 font-mono" placeholder="0.00" data-testid="donation-amount" />
        </label>
      </div>
      <label class="block text-sm">
        <span class="font-medium">{{ t('donationsDepositAccount') }}</span>
        <UiAccountCombo v-model="form.deposit_to_account_id" class="ui-field px-3 py-2" data-testid="donation-deposit-account"
          :options="comboOptions(options?.deposit_accounts ?? [], (account) => ({ value: account.id, label: `${account.code} — ${account.name}` }), { value: null, label: t('nonprofitSelectAccount') })" placeholder="Search accounts…"
        />
        <span class="mt-1 block text-xs text-muted-foreground">Bank or undeposited funds for cash, or the asset account for an in-kind gift.</span>
      </label>
      <label class="block text-sm">
        <span class="font-medium">{{ t('donationsRevenueAccount') }}</span>
        <UiAccountCombo v-model="form.revenue_account_id" class="ui-field px-3 py-2" data-testid="donation-revenue-account"
          :options="comboOptions(options?.income_accounts ?? [], (account) => ({ value: account.id, label: `${account.code} — ${account.name}` }), { value: null, label: t('donationsDefaultRevenue') })" placeholder="Search accounts…"
        />
      </label>
      <label class="flex items-center gap-2 text-sm">
        <input v-model="form.is_restricted" type="checkbox" data-testid="donation-restricted" />
        <span>{{ t('donationsRestrictedGift') }}<span class="block text-xs text-muted-foreground">The donor restricted how this gift may be used.</span></span>
      </label>
      <div v-if="form.is_restricted" class="space-y-4 rounded-lg border border-border p-4">
        <label v-if="options?.tracks_funds" class="block text-sm">
          <span class="font-medium">{{ t('donationsFund') }}</span>
          <select v-model="form.fund_id" class="ui-field px-3 py-2" data-testid="donation-fund">
            <option :value="null">{{ t('donationsNoFund') }}</option>
            <option v-for="fund in options?.funds ?? []" :key="fund.id" :value="fund.id">{{ fund.name }}</option>
          </select>
        </label>
        <label v-if="options?.uses_deferral_method" class="block text-sm">
          <span class="font-medium">{{ t('donationsDeferredAccount') }}</span>
          <UiAccountCombo v-model="form.deferred_account_id" class="ui-field px-3 py-2" data-testid="donation-deferred-account"
            :options="comboOptions(options?.liability_accounts ?? [], (account) => ({ value: account.id, label: `${account.code} — ${account.name}` }), { value: null, label: t('donationsDefaultDeferred') })" placeholder="Search accounts…"
          />
        </label>
        <label class="block text-sm">
          <span class="font-medium">{{ t('donationsRestriction') }}</span>
          <textarea v-model="form.restriction_note" rows="2" class="ui-field px-3 py-2" data-testid="donation-restriction-note" />
        </label>
      </div>
      <label class="block text-sm">
        <span class="font-medium">{{ t('nonprofitNotes') }}</span>
        <textarea v-model="form.notes" rows="2" class="ui-field px-3 py-2" data-testid="donation-notes" />
      </label>
      <div class="flex justify-end gap-2">
        <RouterLink :to="{ name: 'donations', params: { company: slug } }" class="ui-button ui-button-outline">{{ t('nonprofitCancel') }}</RouterLink>
        <button type="submit" class="rounded-md bg-primary px-4 py-2 text-sm text-primary-foreground disabled:opacity-50" :disabled="busy || lock.blocked.value" data-testid="donation-save">{{ t('donationsSave') }}</button>
      </div>
    </form>

    <section v-else-if="current" class="mt-6 max-w-2xl space-y-4" data-testid="donation-show">
      <div class="flex flex-wrap items-center gap-3">
        <UiBadge :tone="current.status === 'posted' ? 'positive' : current.status === 'draft' ? 'warning' : 'neutral'" data-testid="donation-status">{{ documentStatusLabel(current.status) }}</UiBadge>
        <span v-if="current.is_restricted" class="rounded-full border border-amber-300 px-2 py-1 text-xs text-amber-700">{{ t('donationsRestricted') }}</span>
      </div>
      <p class="text-sm text-muted-foreground">{{ current.contact_name || t('donationsAnonymous') }}</p>
      <dl class="grid grid-cols-2 gap-4 rounded-lg border border-border p-5 text-sm">
        <div><dt class="text-muted-foreground">{{ t('donationsGiftType') }}</dt><dd>{{ current.gift_type === 'in_kind' ? t('donationsInKind') : t('donationsCash') }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('donationsDate') }}</dt><dd>{{ current.donation_date }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('donationsAmount') }}</dt><dd class="font-mono font-semibold" data-testid="donation-amount-value">{{ formatCents(current.amount_cents) }}</dd></div>
        <div v-if="current.fund_name"><dt class="text-muted-foreground">{{ t('donationsFund') }}</dt><dd>{{ current.fund_name }}</dd></div>
      </dl>
      <p v-if="current.restriction_note" class="text-sm"><span class="text-muted-foreground">{{ t('donationsRestriction') }}: </span>{{ current.restriction_note }}</p>
      <RouterLink
        v-if="current.journal_entry_id"
        :to="{ name: 'accounting-journals', params: { company: slug, entry: current.journal_entry_id } }"
        class="text-sm text-primary hover:underline"
      >
        {{ t('donationsViewJournal', { id: current.journal_entry_id }) }}
      </RouterLink>

    </section>
  </AppShell>
</template>
