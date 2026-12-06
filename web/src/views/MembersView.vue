<script setup lang="ts">
import { useSalesListSearch } from '@/documents/useSalesListSearch'
import UiPagination from '@/components/ui/UiPagination.vue'
import { documentStatusLabel, formatShortUSDate } from '@/format'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import UiContactCombo from '@/components/ui/UiContactCombo'
import { comboOptions } from '@/components/ui/comboOptions'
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
  type Member,
  type MemberOptions,
  type MemberPayload,
  type NewContactPayload,
  type NonprofitApi,
} from '@/nonprofit/api'

const props = defineProps<{ api?: NonprofitApi; locks?: EditLocksApi }>()
const api = props.api ?? nonprofitApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const lock = useServerEditLock({ locks: props.locks })

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const isCreate = computed(() => route.name === 'members-create')
const isEdit = computed(() => route.name === 'members-edit')
const isShow = computed(() => route.name === 'members-show')
const isForm = computed(() => isCreate.value || isEdit.value)
const routeID = computed(() => {
  const raw = route.params.member
  const parsed = typeof raw === 'string' ? Number.parseInt(raw, 10) : Number.NaN
  return Number.isFinite(parsed) ? parsed : 0
})

const items = ref<Member[]>([])
const options = ref<MemberOptions>()
const current = ref<Member | null>(null)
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
const showInactive = ref(false)
const contactMode = ref<'new' | 'existing'>('new')
const newContact = ref<NewContactPayload>({
  display_name: '',
  company_name: '',
  email: '',
  phone: '',
  billing_line1: '',
  billing_line2: '',
  billing_city: '',
  billing_region: '',
  billing_postal_code: '',
  billing_country: '',
  is_customer: true,
  active: true,
})
const form = ref({
  contact_id: null as number | null,
  membership_level_id: null as number | null,
  joined_on: '',
  started_on: '',
  expires_on: '',
  dues: '',
  auto_renew: false,
  notes: '',
  is_active: true,
})

function describe(err: unknown): string {
  if (err instanceof NonprofitApiError) {
    return err.status === 0 ? t('nonprofitNetworkError') : err.message || t('nonprofitUnexpectedError')
  }
  return err instanceof Error && err.message ? err.message : t('nonprofitUnexpectedError')
}

function blankForm(): void {
  form.value = {
    contact_id: null,
    membership_level_id: null,
    joined_on: options.value?.today ?? '',
    started_on: options.value?.today ?? '',
    expires_on: '',
    dues: '',
    auto_renew: false,
    notes: '',
    is_active: true,
  }
}

function hydrate(member: Member): void {
  current.value = member
  contactMode.value = 'existing'
  form.value = {
    contact_id: member.contact_id ?? null,
    membership_level_id: member.membership_level_id ?? null,
    joined_on: member.joined_on ?? '',
    started_on: member.started_on ?? '',
    expires_on: member.expires_on ?? '',
    dues: member.dues_cents === null || member.dues_cents === undefined ? '' : centsToDecimalString(member.dues_cents),
    auto_renew: member.auto_renew,
    notes: member.notes ?? '',
    is_active: member.is_active,
  }
}

function payload(): MemberPayload | null {
  if (contactMode.value === 'new' && !newContact.value.display_name.trim()) {
    error.value = t('membersNameRequired')
    return null
  }
  if (contactMode.value === 'existing' && !form.value.contact_id) {
    error.value = t('membersContactRequired')
    return null
  }
  let dues: number | null = null
  if (form.value.dues.trim() !== '') {
    dues = parseDecimalToCents(form.value.dues.trim())
    if (dues === null || dues < 0) {
      error.value = t('membersDuesInvalid')
      return null
    }
  }
  return {
    contact_id: form.value.contact_id ?? 0,
    membership_level_id: form.value.membership_level_id,
    joined_on: form.value.joined_on,
    started_on: form.value.started_on,
    expires_on: form.value.expires_on,
    dues_cents: dues,
    auto_renew: form.value.auto_renew,
    notes: form.value.notes,
    is_active: form.value.is_active,
  }
}

function syncMemberQuery(): void {
  void router.replace({ query: {
    ...(query.value.trim() ? { q: query.value.trim() } : {}),
    ...(listPage.value > 1 ? { page: String(listPage.value) } : {}),
  } })
}

function applyMembersFilters(): void {
  listPage.value = 1
  syncMemberQuery()
  void load()
}

function changeMembersPage(page: number): void {
  listPage.value = Math.max(1, page)
  syncMemberQuery()
  void load()
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  status.value = ''
  try {
    options.value = await api.members.options(slug.value)
    if (isCreate.value) {
      blankForm()
    } else if (isEdit.value) {
      hydrate(await api.members.get(slug.value, routeID.value))
      await lock.begin(slug.value, 'members', current.value?.record_id ?? '')
    } else if (isShow.value) {
      current.value = await api.members.get(slug.value, routeID.value)
      await lock.begin(slug.value, 'members', current.value.record_id)
    } else {
      const page = await api.members.list(slug.value, { q: query.value, inactive: showInactive.value, page: listPage.value })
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
    if (isEdit.value) {
      const saved = await api.members.update(slug.value, routeID.value, body, lock.credentials.value)
      await router.push({ name: 'members-show', params: { company: slug.value, member: saved.id } })
      return
    }
    const saved = await api.members.create(
      slug.value,
      body,
      contactMode.value === 'new' ? newContact.value : null,
      lock.credentials.value,
    )
    await router.push({ name: 'members-show', params: { company: slug.value, member: saved.id } })
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function billDues(): Promise<void> {
  if (!current.value) return
  busy.value = true
  error.value = ''
  try {
    const invoice = await api.members.billDues(slug.value, current.value.id, lock.credentials.value)
    await router.push({ name: 'sales-invoices-edit', params: { company: slug.value, id: invoice.id } })
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

async function renew(): Promise<void> {
  if (!current.value) return
  busy.value = true
  error.value = ''
  try {
    current.value = await api.members.renew(slug.value, current.value.id, lock.credentials.value)
    status.value = t('membersRenewed', { date: current.value.expires_on || '' })
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

watch(() => route.fullPath, () => void load())
onMounted(load)
onBeforeUnmount(() => void lock.release())
const { scheduleSearch, searchNow } = useSalesListSearch(applyMembersFilters)
</script>

<template>
  <AppShell>
    <RouterLink v-if="isForm || isShow" :to="{ name: 'members', params: { company: slug } }" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline"><UiIcon name="chevron-left" />{{ t('membersSectionTitle') }}</RouterLink>
    <UiPageHeader :title="isShow ? current?.contact_name || t('membersSectionTitle') : isEdit ? t('membersEditTitle') : isForm ? t('membersCreateTitle') : t('membersSectionTitle')" :description="!isForm && !isShow ? t('membersSectionIntro') : undefined">
      <RouterLink
        v-if="!isForm && !isShow"
        :to="{ name: 'members-create', params: { company: slug } }"
        class="ui-button ui-button-primary"
        data-testid="member-new"
      >
        {{ t('membersNew') }}
      </RouterLink>
      <div v-if="isShow && current" class="flex flex-wrap items-center gap-2">
        <RouterLink :to="{ name: 'members-edit', params: { company: slug, member: current.id } }" class="ui-button ui-button-outline" data-testid="member-edit">{{ t('nonprofitEdit') }}</RouterLink>
        <button type="button" class="ui-button ui-button-outline" :disabled="busy || lock.blocked.value" data-testid="member-renew" @click="renew">{{ t('membersRenew') }}</button>
        <button type="button" class="ui-button ui-button-primary" :disabled="busy || lock.blocked.value" data-testid="member-bill-dues" @click="billDues">{{ t('membersBillDues') }}</button>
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
          <input v-model="query" type="search" placeholder="Member # or name" class="mt-1 rounded-md border border-border bg-card px-3 py-2" data-testid="member-search" @input="scheduleSearch" />
        </label>
        <label class="flex items-center gap-2 pb-2 text-sm">
          <input v-model="showInactive" @change="searchNow" type="checkbox" data-testid="member-inactive" />
          <span>{{ t('membersShowInactive') }}</span>
        </label>
        <button type="submit" class="h-10 rounded-md border border-border px-4 text-sm" data-testid="member-filter">{{ t('nonprofitApply') }}</button>
      </form>
      <div class="mt-4 ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('membersNumber') }}</th>
              <th class="px-4 py-2 text-left">{{ t('membersName') }}</th>
              <th class="px-4 py-2 text-left">{{ t('membersLevel') }}</th>
              <th class="px-4 py-2 text-left">{{ t('nonprofitStatus') }}</th>
              <th class="px-4 py-2 text-left">{{ t('membersExpires') }}</th>
              <th class="px-4 py-2 text-right">{{ t('membersOpenDues') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="row in items" :key="row.id" :class="{ 'opacity-50': !row.is_active }" data-testid="member-row">
              <td class="px-4 py-2">
                <RouterLink :to="{ name: 'members-show', params: { company: slug, member: row.id } }" class="text-primary hover:underline whitespace-nowrap">{{ row.member_no }}</RouterLink>
              </td>
              <td class="px-4 py-2">{{ row.contact_name }}</td>
              <td class="px-4 py-2">{{ row.level_name || '—' }}</td>
              <td class="px-4 py-2"><UiBadge :tone="row.effective_status === 'active' ? 'positive' : row.effective_status === 'lapsed' ? 'warning' : row.effective_status === 'expired' ? 'danger' : 'neutral'">{{ documentStatusLabel(row.effective_status) }}</UiBadge></td>
              <td class="px-4 py-2">{{ formatShortUSDate(row.expires_on) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(row.open_dues_cents) }}</td>
            </tr>
            <tr v-if="!loading && items.length === 0">
              <td colspan="6" class="px-4 py-6 text-center text-muted-foreground">{{ t('membersEmpty') }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <UiPagination v-if="listMeta && listMeta.total_pages > 1" class="mt-4 justify-end"
        :page="listMeta.page" :pages="listMeta.total_pages" :disabled="loading"
        @change="changeMembersPage"
      />
    </template>

    <form v-else-if="isForm" class="mt-6 max-w-2xl space-y-4" @submit.prevent="save" data-testid="member-form">
      <template v-if="!isEdit">
        <div class="flex gap-4 text-sm">
          <label class="flex items-center gap-2"><input v-model="contactMode" type="radio" value="new" data-testid="member-contact-mode-new" />{{ t('membersNewContact') }}</label>
          <label class="flex items-center gap-2"><input v-model="contactMode" type="radio" value="existing" data-testid="member-contact-mode-existing" />{{ t('membersExistingContact') }}</label>
        </div>
        <div v-if="contactMode === 'new'" class="grid gap-4 sm:grid-cols-2">
          <label class="text-sm"><span class="font-medium">{{ t('membersName') }}</span><input v-model="newContact.display_name" class="ui-field px-3 py-2" data-testid="member-new-name" /></label>
          <label class="text-sm"><span class="font-medium">{{ t('membersCompanyName') }}</span><input v-model="newContact.company_name" class="ui-field px-3 py-2" data-testid="member-new-company" /></label>
          <label class="text-sm"><span class="font-medium">{{ t('membersEmail') }}</span><input v-model="newContact.email" type="email" class="ui-field px-3 py-2" data-testid="member-new-email" /></label>
          <label class="text-sm"><span class="font-medium">{{ t('membersPhone') }}</span><input v-model="newContact.phone" class="ui-field px-3 py-2" data-testid="member-new-phone" /></label>
          <h2 class="font-semibold sm:col-span-2">Address</h2>
          <label class="text-sm"><span class="font-medium">{{ t('membersAddress1') }}</span><input v-model="newContact.billing_line1" class="ui-field px-3 py-2" data-testid="member-new-line1" /></label>
          <label class="text-sm"><span class="font-medium">{{ t('membersAddress2') }}</span><input v-model="newContact.billing_line2" class="ui-field px-3 py-2" /></label>
          <label class="text-sm"><span class="font-medium">{{ t('membersCity') }}</span><input v-model="newContact.billing_city" class="ui-field px-3 py-2" /></label>
          <label class="text-sm"><span class="font-medium">State</span><input v-model="newContact.billing_region" class="ui-field px-3 py-2" /></label>
          <label class="text-sm"><span class="font-medium">ZIP code</span><input v-model="newContact.billing_postal_code" class="ui-field px-3 py-2" /></label>
          <label class="text-sm"><span class="font-medium">{{ t('membersCountry') }}</span><input v-model="newContact.billing_country" maxlength="2" class="ui-field px-3 py-2 uppercase" placeholder="US" data-testid="member-new-country" /><span class="mt-1 block text-xs text-muted-foreground">Two-letter code</span></label>
        </div>
      </template>
      <label v-if="isEdit || contactMode === 'existing'" class="block text-sm">
        <span class="font-medium">{{ isEdit ? t('membersContact') : t('membersSelectContact') }}</span>
        <UiContactCombo v-model="form.contact_id" class="ui-field px-3 py-2" data-testid="member-contact"
          :options="comboOptions(options?.contacts ?? [], (contact) => ({ value: contact.id, label: contact.display_name }), { value: null, label: t('membersSelectContact') })" placeholder="Search contacts…"
        />
      </label>
      <label class="block text-sm">
        <span class="font-medium">{{ t('membersLevel') }}</span>
        <select v-model="form.membership_level_id" class="ui-field px-3 py-2" data-testid="member-level">
          <option :value="null">{{ t('membersNoLevel') }}</option>
          <option v-for="level in options?.levels ?? []" :key="level.id" :value="level.id">{{ level.name }} ({{ formatCents(level.default_dues_cents) }})</option>
        </select>
      </label>
      <div class="grid gap-4 sm:grid-cols-3">
        <label class="text-sm"><span class="font-medium">{{ t('membersJoined') }}</span><input v-model="form.joined_on" type="date" class="ui-field px-3 py-2" data-testid="member-joined" /></label>
        <label class="text-sm"><span class="font-medium">{{ t('membersStarted') }}</span><input v-model="form.started_on" type="date" class="ui-field px-3 py-2" data-testid="member-started" /></label>
        <label class="text-sm"><span class="font-medium">{{ t('membersExpires') }}</span><input v-model="form.expires_on" type="date" class="ui-field px-3 py-2" data-testid="member-expires" /></label>
      </div>
      <label class="block text-sm">
        <span class="font-medium">{{ t('membersDuesOverride') }}</span>
        <input v-model="form.dues" class="ui-field px-3 py-2 font-mono" :placeholder="t('membersDuesPlaceholder')" data-testid="member-dues" />
        <span class="mt-1 block text-xs text-muted-foreground">Leave blank to use the level default.</span>
      </label>
      <label class="flex items-center gap-2 text-sm"><input v-model="form.auto_renew" type="checkbox" data-testid="member-auto-renew" /><span>{{ t('membersAutoRenew') }}<span class="block text-xs text-muted-foreground">Generate dues invoices automatically each billing period.</span></span></label>
      <label class="block text-sm"><span class="font-medium">{{ t('nonprofitNotes') }}</span><textarea v-model="form.notes" rows="2" class="ui-field px-3 py-2" data-testid="member-notes" /></label>
      <label class="flex items-center gap-2 text-sm"><input v-model="form.is_active" type="checkbox" data-testid="member-active" /><span>{{ t('membersActive') }}</span></label>
      <div class="flex justify-end gap-2">
        <RouterLink :to="{ name: 'members', params: { company: slug } }" class="ui-button ui-button-outline">{{ t('nonprofitCancel') }}</RouterLink>
        <button type="submit" class="rounded-md bg-primary px-4 py-2 text-sm text-primary-foreground disabled:opacity-50" :disabled="busy || lock.blocked.value" data-testid="member-save">{{ t('membersSaveButton') }}</button>
      </div>
    </form>

    <section v-else-if="current" class="mt-6 max-w-3xl space-y-4" data-testid="member-show">
      <div class="flex flex-wrap items-center gap-3">
        <span class="rounded-full border border-border px-2 py-1 text-xs" data-testid="member-status">{{ documentStatusLabel(current.effective_status) }}</span>
      </div>
      <p class="text-sm text-muted-foreground">{{ current.member_no }} · {{ current.level_name || t('membersNoLevel') }}</p>
      <dl class="grid grid-cols-2 gap-4 rounded-lg border border-border p-5 text-sm sm:grid-cols-4">
        <div><dt class="text-muted-foreground">{{ t('membersJoined') }}</dt><dd>{{ current.joined_on || '—' }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('membersStarted') }}</dt><dd>{{ current.started_on || '—' }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('membersExpires') }}</dt><dd>{{ current.expires_on || '—' }}</dd></div>
        <div><dt class="text-muted-foreground">{{ t('membersDues') }}</dt><dd class="font-mono">{{ formatCents(current.effective_dues_cents) }}</dd></div>
      </dl>
      <p v-if="current.auto_renew" class="text-sm text-muted-foreground" data-testid="member-auto-renew-note">
        {{ current.next_renewal_date ? t('membersNextRenewal', { date: current.next_renewal_date }) : t('membersAutoRenewPending') }}
      </p>

      <h2 class="mt-8 text-lg font-semibold">{{ t('membersDuesInvoices') }}</h2>
      <div class="ui-card overflow-x-auto">
        <table class="ui-table">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left">{{ t('membersInvoiceNo') }}</th>
              <th class="px-4 py-2 text-left">{{ t('membersInvoiceDate') }}</th>
              <th class="px-4 py-2 text-left">{{ t('nonprofitStatus') }}</th>
              <th class="px-4 py-2 text-right">{{ t('membersTotal') }}</th>
              <th class="px-4 py-2 text-right">{{ t('membersBalance') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="invoice in current.invoices" :key="invoice.id" data-testid="member-invoice-row">
              <td class="px-4 py-2">
                <RouterLink :to="{ name: 'sales-invoices-edit', params: { company: slug, id: invoice.id } }" class="text-primary hover:underline">{{ invoice.invoice_no }}</RouterLink>
              </td>
              <td class="px-4 py-2 whitespace-nowrap">{{ invoice.invoice_date }}</td>
              <td class="px-4 py-2">{{ documentStatusLabel(invoice.status) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(invoice.total_cents) }}</td>
              <td class="px-4 py-2 whitespace-nowrap text-right font-mono">{{ formatCents(invoice.balance_cents) }}</td>
            </tr>
            <tr v-if="current.invoices.length === 0">
              <td colspan="5" class="px-4 py-6 text-center text-muted-foreground">{{ t('membersNoInvoices') }}</td>
            </tr>
          </tbody>
        </table>
      </div>


    </section>
  </AppShell>
</template>
