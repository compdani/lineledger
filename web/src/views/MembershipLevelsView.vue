<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { centsToDecimalString, formatCents, parseDecimalToCents } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'
import {
  NonprofitApiError,
  nonprofitApi,
  type MembershipLevel,
  type MembershipLevelOptions,
  type MembershipLevelPayload,
  type NonprofitApi,
} from '@/nonprofit/api'

const props = defineProps<{ api?: NonprofitApi; locks?: EditLocksApi }>()
const api = props.api ?? nonprofitApi
const { t } = useI18n()
const route = useRoute()
const lock = useServerEditLock({ locks: props.locks })

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const items = ref<MembershipLevel[]>([])
const options = ref<MembershipLevelOptions>()
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const status = ref('')
const editorOpen = ref(false)
const editing = ref<MembershipLevel | null>(null)
const form = ref({
  name: '',
  dues: '',
  billing_frequency: 'annual',
  revenue_account_id: null as number | null,
  default_terms_id: null as number | null,
  default_tax_code_id: null as number | null,
  is_active: true,
})

const frequencyLabels: Record<string, string> = {
  weekly: 'Weekly',
  monthly: 'Monthly',
  quarterly: 'Quarterly',
  semi_annual: 'Semi-annual',
  annual: 'Annual',
}

function formatFrequency(value: string): string {
  return frequencyLabels[value] ?? value.replace(/_/g, ' ').replace(/^[a-z]/, (letter) => letter.toUpperCase())
}

function describe(err: unknown): string {
  if (err instanceof NonprofitApiError) {
    return err.status === 0 ? t('nonprofitNetworkError') : err.message || t('nonprofitUnexpectedError')
  }
  return err instanceof Error && err.message ? err.message : t('nonprofitUnexpectedError')
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    ;[items.value, options.value] = await Promise.all([api.levels.list(slug.value), api.levels.options(slug.value)])
  } catch (err) {
    error.value = describe(err)
  } finally {
    loading.value = false
  }
}

function openCreate(): void {
  void lock.release()
  editing.value = null
  form.value = {
    name: '',
    dues: '',
    billing_frequency: 'annual',
    revenue_account_id: null,
    default_terms_id: null,
    default_tax_code_id: null,
    is_active: true,
  }
  editorOpen.value = true
  error.value = ''
}

async function openEdit(level: MembershipLevel): Promise<void> {
  editing.value = level
  form.value = {
    name: level.name,
    dues: centsToDecimalString(level.default_dues_cents),
    billing_frequency: level.billing_frequency || 'annual',
    revenue_account_id: level.revenue_account_id ?? null,
    default_terms_id: level.default_terms_id ?? null,
    default_tax_code_id: level.default_tax_code_id ?? null,
    is_active: level.is_active,
  }
  editorOpen.value = true
  error.value = ''
  await lock.begin(slug.value, 'membership_levels', level.record_id)
}

function closeEditor(): void {
  editorOpen.value = false
  editing.value = null
  error.value = ''
  void lock.release()
}

function payload(): MembershipLevelPayload | null {
  if (!form.value.name.trim()) {
    error.value = t('membershipLevelsNameRequired')
    return null
  }
  const dues = form.value.dues.trim() === '' ? 0 : parseDecimalToCents(form.value.dues.trim())
  if (dues === null || dues < 0) {
    error.value = t('membershipLevelsDuesInvalid')
    return null
  }
  return {
    name: form.value.name,
    default_dues_cents: dues,
    billing_frequency: form.value.billing_frequency,
    revenue_account_id: form.value.revenue_account_id,
    default_terms_id: form.value.default_terms_id,
    default_tax_code_id: form.value.default_tax_code_id,
    is_active: form.value.is_active,
  }
}

async function save(): Promise<void> {
  const body = payload()
  if (!body) return
  busy.value = true
  error.value = ''
  try {
    if (editing.value) {
      await api.levels.update(slug.value, editing.value.id, body, lock.credentials.value)
      status.value = t('membershipLevelsSaved')
    } else {
      await api.levels.create(slug.value, body)
      status.value = t('membershipLevelsSaved')
    }
    closeEditor()
    await load()
  } catch (err) {
    error.value = describe(err)
  } finally {
    busy.value = false
  }
}

onMounted(load)
onBeforeUnmount(() => void lock.release())
</script>

<template>
  <AppShell>
    <SettingsLayout>
      <div class="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h2 class="text-base font-semibold">{{ t('membershipLevelsTitle') }}</h2>
          <p class="mt-1 max-w-2xl text-sm text-muted-foreground">{{ t('membershipLevelsIntro') }}</p>
        </div>
        <button type="button" class="ui-button ui-button-primary" data-testid="membership-level-new" @click="openCreate">
          <UiIcon name="plus" /> {{ t('membershipLevelsNew') }}
        </button>
      </div>

      <div class="mt-4 space-y-3">
        <Notice v-if="error && !editorOpen" kind="error" :message="error" />
        <Notice v-if="status" kind="status" :message="status" />
        <Notice v-if="lock.blocked.value || lock.state.value === 'lost'" kind="error" :message="lock.message.value || t('editLockExpired')" />
      </div>

      <div class="mt-6 overflow-x-auto rounded-lg border border-border bg-card">
        <table class="ui-table w-full text-sm">
          <thead class="bg-muted">
            <tr>
              <th class="px-4 py-2 text-left font-medium">{{ t('membershipLevelsName') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-right font-medium">{{ t('membershipLevelsDefaultDues') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('membershipLevelsBilling') }}</th>
              <th class="px-4 py-2 text-left font-medium">{{ t('membershipLevelsRevenueAccount') }}</th>
              <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('nonprofitStatus') }}</th>
              <th class="px-4 py-2"></th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-for="level in items" :key="level.id" :class="{ 'opacity-50': !level.is_active }" data-testid="membership-level-row">
              <td class="px-4 py-2 font-medium">{{ level.name }}</td>
              <td class="whitespace-nowrap px-4 py-2 text-right font-mono tabular-nums">{{ formatCents(level.default_dues_cents) }}</td>
              <td class="whitespace-nowrap px-4 py-2">{{ formatFrequency(level.billing_frequency) }}</td>
              <td class="px-4 py-2 text-muted-foreground">{{ level.revenue_account_name || '—' }}</td>
              <td class="whitespace-nowrap px-4 py-2">
                <UiBadge :tone="level.is_active ? 'positive' : 'neutral'">{{ level.is_active ? t('nonprofitActive') : t('nonprofitInactive') }}</UiBadge>
              </td>
              <td class="whitespace-nowrap px-4 py-2 text-right">
                <button type="button" class="ui-button ui-button-ghost ui-button-sm" data-testid="membership-level-edit" @click="openEdit(level)">
                  <UiIcon name="pencil" /> {{ t('nonprofitEdit') }}
                </button>
              </td>
            </tr>
            <tr v-if="!loading && items.length === 0">
              <td colspan="6" class="px-4 py-6 text-center text-muted-foreground">{{ t('membershipLevelsEmpty') }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <UiModal :open="editorOpen" :label="editing ? t('membershipLevelsEditTitle') : t('membershipLevelsCreateTitle')" class="max-w-lg" @close="closeEditor">
        <form v-if="editorOpen" class="space-y-4 p-6" data-testid="membership-level-form" @submit.prevent="save">
          <h2 class="text-lg font-semibold">{{ editing ? t('membershipLevelsEditTitle') : t('membershipLevelsCreateTitle') }}</h2>
          <Notice v-if="error" kind="error" :message="error" />
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('membershipLevelsName') }}</span>
            <input v-model="form.name" class="ui-field" autofocus data-testid="membership-level-name" />
          </label>
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('membershipLevelsDefaultDues') }}</span>
              <input v-model="form.dues" class="ui-field font-mono" placeholder="0.00" data-testid="membership-level-dues" />
            </label>
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('membershipLevelsBilling') }}</span>
              <select v-model="form.billing_frequency" class="ui-field" data-testid="membership-level-frequency">
                <option value="weekly">Weekly</option>
                <option value="monthly">Monthly</option>
                <option value="quarterly">Quarterly</option>
                <option value="semi_annual">Semi-annual</option>
                <option value="annual">Annual</option>
              </select>
            </label>
          </div>
          <label class="grid gap-1 text-sm font-medium">
            <span>{{ t('membershipLevelsRevenueAccount') }}</span>
            <select v-model="form.revenue_account_id" class="ui-field" data-testid="membership-level-revenue-account">
              <option :value="null">{{ t('nonprofitSelectAccount') }}</option>
              <option v-for="account in options?.income_accounts ?? []" :key="account.id" :value="account.id">{{ account.code }} — {{ account.name }}</option>
            </select>
          </label>
          <div class="grid gap-4 sm:grid-cols-2">
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('membershipLevelsDefaultTerms') }}</span>
              <select v-model="form.default_terms_id" class="ui-field">
                <option :value="null">{{ t('membershipLevelsNone') }}</option>
                <option v-for="term in options?.payment_terms ?? []" :key="term.id" :value="term.id">{{ term.name }}</option>
              </select>
            </label>
            <label class="grid gap-1 text-sm font-medium">
              <span>{{ t('membershipLevelsDefaultTaxCode') }}</span>
              <select v-model="form.default_tax_code_id" class="ui-field">
                <option :value="null">{{ t('membershipLevelsNone') }}</option>
                <option v-for="code in options?.tax_codes ?? []" :key="code.id" :value="code.id">{{ code.code }} — {{ code.name }}</option>
              </select>
            </label>
          </div>
          <label class="flex items-center gap-2 text-sm"><input v-model="form.is_active" type="checkbox" data-testid="membership-level-active" /><span>{{ t('membershipLevelsActive') }}</span></label>
          <div class="flex justify-end gap-2 pt-2">
            <button type="button" class="ui-button ui-button-ghost" data-testid="membership-level-cancel" @click="closeEditor">{{ t('nonprofitCancel') }}</button>
            <button type="submit" class="ui-button ui-button-primary" :disabled="busy || lock.blocked.value" data-testid="membership-level-save">{{ t('membershipLevelsSave') }}</button>
          </div>
        </form>
      </UiModal>
    </SettingsLayout>
  </AppShell>
</template>
