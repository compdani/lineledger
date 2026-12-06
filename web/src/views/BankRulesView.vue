<script setup lang="ts">
import UiAccountCombo from '@/components/ui/UiAccountCombo.vue'
import UiContactCombo from '@/components/ui/UiContactCombo.vue'
import UiModal from '@/components/ui/UiModal.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { companyBySlug } from '@/auth/me'
import { cachedMe } from '@/auth/session'
import {
  BANK_RULE_MATCH_TYPES,
  BankRulesApiError,
  bankRuleFieldMessage,
  bankRulesApi,
  isBankRuleCategory,
  type BankRule,
  type BankRuleAccountOption,
  type BankRuleContactOption,
  type BankRuleMatchType,
  type BankRuleSavePayload,
  type BankRulesApi,
} from '@/banking/bankRulesApi'
import { bankRuleMessages } from '@/banking/bankRulesMessages'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'

const props = defineProps<{
  api?: BankRulesApi
}>()

const api = props.api ?? bankRulesApi
const { t } = useI18n({
  useScope: 'local',
  inheritLocale: true,
  messages: bankRuleMessages,
})
const route = useRoute()

const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))
const me = computed(() => cachedMe('staff'))
const company = computed(() => (me.value ? companyBySlug(me.value, slug.value) : undefined))

interface RuleForm {
  id: number | null
  name: string
  matchType: BankRuleMatchType
  pattern: string
  accountId: number | null
  contactId: number | null
  priority: string
  active: boolean
}

const rules = ref<BankRule[]>([])
const accounts = ref<BankRuleAccountOption[]>([])
const contacts = ref<BankRuleContactOption[]>([])
const loading = ref(true)
const busy = ref(false)
const loadError = ref('')
const errorText = ref('')
const statusText = ref('')
const formOpen = ref(false)
const formError = ref('')
const form = ref<RuleForm>(blankForm())
const pendingDeleteId = ref<number | null>(null)

const matchTypes = BANK_RULE_MATCH_TYPES

const categoryOptions = computed(() => {
  const options = accounts.value.filter((account) => isBankRuleCategory(account))
  const selected = form.value.accountId
  if (selected && !options.some((account) => account.id === selected)) {
    const current = accounts.value.find((account) => account.id === selected)
    if (current) {
      options.push(current)
    }
  }
  return options.sort(
    (a, b) =>
      a.code.localeCompare(b.code, undefined, { numeric: true }) ||
      a.name.localeCompare(b.name) ||
      a.id - b.id,
  )
})

const contactOptions = computed(() => {
  const options = contacts.value.filter((contact) => contact.active)
  const selected = form.value.contactId
  if (selected && !options.some((contact) => contact.id === selected)) {
    const current = contacts.value.find((contact) => contact.id === selected)
    if (current) {
      options.push(current)
    }
  }
  return options.sort((a, b) => {
    if (a.is_vendor !== b.is_vendor) {
      return a.is_vendor ? -1 : 1
    }
    return a.display_name.localeCompare(b.display_name) || a.id - b.id
  })
})

function blankForm(): RuleForm {
  return {
    id: null,
    name: '',
    matchType: 'contains',
    pattern: '',
    accountId: null,
    contactId: null,
    priority: '0',
    active: true,
  }
}

function describe(err: unknown): string {
  if (err instanceof BankRulesApiError) {
    if (err.status === 0) {
      return t('bankRulesNetworkError')
    }
    return bankRuleFieldMessage(err.payload) || err.message || t('bankRulesUnexpectedError')
  }
  if (err instanceof Error && err.message) {
    return err.message
  }
  return t('bankRulesUnexpectedError')
}

function matchLabel(matchType: string): string {
  switch (matchType) {
    case 'contains':
      return t('bankRulesMatchContains')
    case 'starts_with':
      return t('bankRulesMatchStartsWith')
    case 'equals':
      return t('bankRulesMatchEquals')
    case 'regex':
      return t('bankRulesMatchRegex')
    case 'merchant_key':
      return t('bankRulesMatchMerchantKey')
    default:
      return matchType
  }
}

function accountLabel(account: BankRuleAccountOption): string {
  return t('bankRulesAccountLabel', { code: account.code, name: account.name })
}

function accountById(id: number | null | undefined): BankRuleAccountOption | undefined {
  if (!id) {
    return undefined
  }
  return accounts.value.find((account) => account.id === id)
}

function contactById(id: number | null | undefined): BankRuleContactOption | undefined {
  if (!id) {
    return undefined
  }
  return contacts.value.find((contact) => contact.id === id)
}

function whenText(rule: BankRule): string {
  return t('bankRulesWhen', { match: matchLabel(rule.match_type), pattern: rule.match_pattern })
}

function categoryText(rule: BankRule): string {
  const account = accountById(rule.action_account_id)
  if (!account) {
    return String(rule.action_account_id)
  }
  return accountLabel(account)
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  errorText.value = ''
  statusText.value = ''
  formOpen.value = false
  form.value = blankForm()
  pendingDeleteId.value = null
  try {
    const companySlug = slug.value
    const [listed, options] = await Promise.all([api.list(companySlug), api.listOptions(companySlug)])
    if (companySlug === slug.value) {
      rules.value = listed
      accounts.value = options.accounts
      contacts.value = options.contacts
    }
  } catch (err) {
    loadError.value = describe(err)
    rules.value = []
  } finally {
    loading.value = false
  }
}

function openCreate(): void {
  form.value = blankForm()
  formError.value = ''
  formOpen.value = true
  pendingDeleteId.value = null
}

function openEdit(rule: BankRule): void {
  formError.value = ''
  pendingDeleteId.value = null
  form.value = {
    id: rule.id,
    name: rule.name,
    matchType: isMatchType(rule.match_type) ? rule.match_type : 'contains',
    pattern: rule.match_pattern,
    accountId: rule.action_account_id,
    contactId: rule.action_contact_id,
    priority: String(rule.priority),
    active: rule.is_active,
  }
  formOpen.value = true

}

function isMatchType(value: string): value is BankRuleMatchType {
  return (BANK_RULE_MATCH_TYPES as readonly string[]).includes(value)
}

function onMatchType(event: Event): void {
  const value = (event.target as HTMLSelectElement).value
  form.value.matchType = isMatchType(value) ? value : 'contains'
}

function cancelForm(): void {
  formOpen.value = false
  formError.value = ''
  form.value = blankForm()
}

function parsedPriority(): number | null {
  const text = String(form.value.priority ?? '').trim()
  if (text === '') {
    return 0
  }
  if (!/^\d+$/.test(text)) {
    return null
  }
  const value = Number(text)
  return Number.isSafeInteger(value) ? value : null
}

function payloadFromForm(): BankRuleSavePayload | null {
  const name = form.value.name.trim()
  const pattern = form.value.pattern
  const accountId = numericId(form.value.accountId)
  const priority = parsedPriority()
  if (!name) {
    formError.value = t('bankRulesRequiredName')
    return null
  }
  if (!pattern.trim()) {
    formError.value = t('bankRulesRequiredPattern')
    return null
  }
  if (!accountId) {
    formError.value = t('bankRulesRequiredAccount')
    return null
  }
  if (priority === null) {
    formError.value = t('bankRulesInvalidPriority')
    return null
  }
  return {
    name,
    match_type: form.value.matchType,
    match_pattern: pattern,
    action_account_id: accountId,
    action_contact_id: numericId(form.value.contactId) ?? 0,
    priority,
    is_active: form.value.active,
  }
}

function numericId(value: number | string | null): number | null {
  if (typeof value === 'string') {
    if (!/^\d+$/.test(value)) {
      return null
    }
    const parsed = Number.parseInt(value, 10)
    return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null
  }
  return value !== null && value > 0 ? value : null
}

async function save(): Promise<void> {
  formError.value = ''
  const payload = payloadFromForm()
  if (!payload || busy.value) {
    return
  }
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    if (form.value.id) {
      await api.update(slug.value, form.value.id, payload)
    } else {
      await api.create(slug.value, payload)
    }
    rules.value = await api.list(slug.value)
    formOpen.value = false
    form.value = blankForm()
    statusText.value = t('bankRulesSaved')
  } catch (err) {
    formError.value = describe(err)
  } finally {
    busy.value = false
  }
}

function askDelete(id: number): void {
  pendingDeleteId.value = id
}

function cancelDelete(): void {
  pendingDeleteId.value = null
}

async function confirmDelete(id: number): Promise<void> {
  if (busy.value) {
    return
  }
  busy.value = true
  errorText.value = ''
  statusText.value = ''
  try {
    await api.remove(slug.value, id)
    rules.value = rules.value.filter((rule) => rule.id !== id)
    if (form.value.id === id) {
      cancelForm()
    }
    pendingDeleteId.value = null
    statusText.value = t('bankRulesDeleted')
  } catch (err) {
    errorText.value = describe(err)
  } finally {
    busy.value = false
  }
}

watch(
  () => route.params.company,
  () => {
    void load()
  },
)

onMounted(() => {
  void load()
})
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div>
        <RouterLink
          :to="{ name: 'banking', params: { company: slug } }"
          class="text-sm text-muted-foreground underline-offset-2 hover:underline"
          data-testid="bank-rules-back"
        >
          ← {{ t('bankRulesBack') }}
        </RouterLink>
        <p v-if="company" class="mt-2 text-sm text-muted-foreground">{{ company.name }}</p>
        <h1 class="mt-1 text-2xl leading-tight font-semibold tracking-tight">{{ t('bankRulesTitle') }}</h1>
        <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('bankRulesIntro') }}</p>
      </div>
      <button
        type="button"
        class="ui-button ui-button-primary"
        data-testid="new-bank-rule"
        :disabled="busy || loading"
        @click="openCreate"
      >
        {{ t('bankRulesNew') }}
      </button>
    </div>

    <div class="mt-4 space-y-3">
      <Notice v-if="loadError" kind="error" :message="loadError" />
      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
    </div>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('bankRulesLoading') }}</p>

    <template v-else>
      <UiModal v-if="formOpen" open :label="form.id ? t('bankRulesEdit') : t('bankRulesNew')" class="max-w-lg" @close="cancelForm">
        <form
          class="space-y-4 p-5"
          data-testid="bank-rule-form"
          @submit.prevent="save"
        >
          <h2 class="text-lg font-semibold">{{ form.id ? t('bankRulesEdit') : t('bankRulesNew') }}</h2>
          <Notice v-if="formError" kind="error" :message="formError" />

          <div>
            <label class="text-sm font-medium" for="bank-rule-name">{{ t('bankRulesName') }}</label>
            <input
              id="bank-rule-name"
              v-model="form.name"
              type="text"
              required
              maxlength="255"
              class="ui-field mt-1 px-3 py-2"
              data-testid="bank-rule-name"
            />
          </div>

          <div class="grid gap-4 md:grid-cols-2">
            <div>
              <label class="text-sm font-medium" for="bank-rule-match-type">{{ t('bankRulesMatch') }}</label>
              <select
                id="bank-rule-match-type"
                :value="form.matchType"
                class="ui-field mt-1 px-3 py-2"
                data-testid="bank-rule-match-type"
                @change="onMatchType"
              >
                <option v-for="matchType in matchTypes" :key="matchType" :value="matchType">
                  {{ matchLabel(matchType) }}
                </option>
              </select>
            </div>
            <div>
              <label class="text-sm font-medium" for="bank-rule-pattern">{{ t('bankRulesPattern') }}</label>
              <input
                id="bank-rule-pattern"
                v-model="form.pattern"
                type="text"
                required
                maxlength="255"
                class="ui-field mt-1 px-3 py-2"
                data-testid="bank-rule-pattern"
              />
            </div>
          </div>

          <div>
            <label class="text-sm font-medium" for="bank-rule-account">{{ t('bankRulesAccount') }}</label>
            <UiAccountCombo
              id="bank-rule-account"
              :model-value="form.accountId"
              clearable
              :options="categoryOptions.map(account => ({ value: account.id, label: accountLabel(account) }))"
              :placeholder="t('bankRulesAccountPlaceholder')"
              class="mt-1"
              data-testid="bank-rule-account"
              @update:model-value="form.accountId = numericId($event)"
            />
            <p v-if="!categoryOptions.length" class="mt-1 text-xs text-muted-foreground">
              {{ t('bankRulesNoCategories') }}
            </p>
          </div>

          <div>
            <label class="text-sm font-medium" for="bank-rule-contact">{{ t('bankRulesContact') }}</label>
            <UiContactCombo
              id="bank-rule-contact"
              :model-value="form.contactId"
              clearable
              :options="contactOptions.map(contact => ({ value: contact.id, label: contact.display_name }))"
              :placeholder="t('bankRulesContactNone')"
              class="mt-1"
              data-testid="bank-rule-contact"
              @update:model-value="form.contactId = numericId($event)"
            />
            <p class="mt-1 text-xs text-muted-foreground">{{ t('bankRulesContactHint') }}</p>
          </div>

          <div class="grid gap-4 md:grid-cols-2">
            <div>
              <label class="text-sm font-medium" for="bank-rule-priority">{{ t('bankRulesPriority') }}</label>
              <input
                id="bank-rule-priority"
                v-model="form.priority"
                type="number"
                min="0"
                step="1"
                class="ui-field mt-1 px-3 py-2"
                data-testid="bank-rule-priority"
              />
              <p class="mt-1 text-xs text-muted-foreground">{{ t('bankRulesPriorityHint') }}</p>
            </div>
            <div class="flex items-end">
              <label class="inline-flex items-center gap-2 text-sm font-medium">
                <input v-model="form.active" type="checkbox" data-testid="bank-rule-active" />
                {{ t('bankRulesActive') }}
              </label>
            </div>
          </div>

          <div class="flex justify-end gap-2">
            <button
              type="button"
              class="ui-button ui-button-outline"
              data-testid="bank-rule-cancel"
              @click="cancelForm"
            >
              {{ t('bankRulesCancel') }}
            </button>
            <button
              type="submit"
              class="ui-button ui-button-primary"
              data-testid="bank-rule-save"
              :disabled="busy"
            >
              {{ t('bankRulesSave') }}
            </button>
          </div>
        </form>
      </UiModal>

      <div class="ui-card mt-6 overflow-x-auto min-w-0">
        <table class="ui-table min-w-[44rem]" :aria-label="t('bankRulesTitle')">
          <thead class="bg-muted text-left text-xs uppercase text-muted-foreground">
            <tr>
              <th scope="col" class="px-3 py-2">{{ t('bankRulesColPriority') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('bankRulesColName') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('bankRulesColWhen') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('bankRulesColAccount') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('bankRulesColVendor') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('bankRulesColActive') }}</th>
              <th scope="col" class="px-3 py-2">{{ t('bankRulesColActions') }}</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-border">
            <tr v-if="!rules.length">
              <td colspan="7" class="px-3 py-8 text-center text-muted-foreground wrap-anywhere">{{ t('bankRulesEmpty') }}</td>
            </tr>
            <tr
              v-for="rule in rules"
              :key="rule.id"
              data-testid="bank-rule-row"
              :class="rule.is_active ? '' : 'opacity-50'"
            >
              <td class="px-3 py-2 font-mono wrap-anywhere" :data-testid="`bank-rule-priority-${rule.id}`">{{ rule.priority }}</td>
              <td class="px-3 py-2 wrap-anywhere">{{ rule.name }}</td>
              <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ whenText(rule) }}</td>
              <td class="px-3 py-2 text-muted-foreground wrap-anywhere">{{ categoryText(rule) }}</td>
              <td class="px-3 py-2 text-muted-foreground wrap-anywhere" data-testid="bank-rule-vendor">
                {{ contactById(rule.action_contact_id)?.display_name || '—' }}
              </td>
              <td class="px-3 py-2 wrap-anywhere" :data-testid="`bank-rule-enabled-${rule.id}`">
                {{ rule.is_active ? t('bankRulesActive') : t('bankRulesInactive') }}
              </td>
              <td class="px-3 py-2 text-right whitespace-nowrap tabular-nums">
                <div class="flex flex-wrap justify-end gap-2">
                  <button
                    type="button"
                    class="text-sm font-medium underline-offset-2 hover:underline"
                    :data-testid="`bank-rule-edit-${rule.id}`"
                    @click="openEdit(rule)"
                  >
                    {{ t('bankRulesEditAction') }}
                  </button>
                  <button
                    v-if="pendingDeleteId !== rule.id"
                    type="button"
                    class="text-sm font-medium text-destructive underline-offset-2 hover:underline"
                    :data-testid="`bank-rule-delete-${rule.id}`"
                    @click="askDelete(rule.id)"
                  >
                    {{ t('bankRulesDelete') }}
                  </button>
                  <template v-else>
                    <span class="text-sm">{{ t('bankRulesDeleteConfirm') }}</span>
                    <button
                      type="button"
                      class="text-sm font-medium text-destructive"
                      :data-testid="`bank-rule-delete-yes-${rule.id}`"
                      :disabled="busy"
                      @click="confirmDelete(rule.id)"
                    >
                      {{ t('bankRulesDelete') }}
                    </button>
                    <button type="button" class="text-sm font-medium" @click="cancelDelete">
                      {{ t('bankRulesCancel') }}
                    </button>
                  </template>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </AppShell>
</template>
