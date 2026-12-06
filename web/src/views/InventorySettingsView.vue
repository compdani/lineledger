<script setup lang="ts">
import { formAccountOptions, type FormAccountOption } from '@/reference/api'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { type AccountingApi } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import {
  inventoryApi,
  type CostingMethod,
  type InventoryApi,
  type InventorySettings,
} from '@/inventory/api'

const props = defineProps<{
  api?: InventoryApi
  accounts?: Pick<AccountingApi, 'listAllAccounts'>
}>()
const api = props.api ?? inventoryApi
const { t } = useI18n()
const route = useRoute()
const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))

const settings = ref<InventorySettings | null>(null)
const accounts = ref<FormAccountOption[]>([])
const loading = ref(true)
const saving = ref(false)
const error = ref('')
const saved = ref('')
const optionsLoaded = ref(false)
const costingMethod = ref<CostingMethod>('weighted_average')
const assetAccount = ref(0)
const cogsAccount = ref(0)

const assetAccounts = computed(() =>
  [...accounts.value]
    .filter((row) => row.id === settings.value?.default_inventory_asset_account_id ||
      row.id === assetAccount.value || (row.active && row.subtype === 'inventory'))
    .sort((a, b) => a.code.localeCompare(b.code) || a.id - b.id),
)
const cogsAccounts = computed(() =>
  [...accounts.value]
    .filter((row) => row.id === settings.value?.default_cogs_account_id ||
      row.id === cogsAccount.value ||
      (row.active && (row.subtype === 'cost_of_goods_sold' || row.subtype === 'expense')))
    .sort((a, b) => a.code.localeCompare(b.code) || a.id - b.id),
)

function accountLabel(row: FormAccountOption): string {
  return `${row.code} — ${row.name}`
}

async function load(): Promise<void> {
  loading.value = true
  optionsLoaded.value = false
  error.value = ''
  try {
    settings.value = await api.getSettings(slug.value)
    costingMethod.value = settings.value.costing_method
    assetAccount.value = settings.value.default_inventory_asset_account_id
    cogsAccount.value = settings.value.default_cogs_account_id
    accounts.value = await (props.accounts?.listAllAccounts(slug.value) ?? formAccountOptions(slug.value, 'inventory-settings'))
    optionsLoaded.value = true
  } catch {
    error.value = t('inventorySettingsLoadFailed')
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  if (!optionsLoaded.value) return
  saving.value = true
  error.value = ''
  saved.value = ''
  try {
    settings.value = await api.saveSettings(slug.value, {
      ...(settings.value?.can_change_costing_method ? { costing_method: costingMethod.value } : {}),
      default_inventory_asset_account_id: assetAccount.value,
      default_cogs_account_id: cogsAccount.value,
    })
    costingMethod.value = settings.value.costing_method
    saved.value = t('settingsSaved')
  } catch {
    error.value = t('settingsSaveFailed')
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <AppShell>
    <SettingsLayout>

    <h2 class="text-base font-semibold">{{ t('inventorySettingsTitle') }}</h2>
    <p class="mt-2 max-w-2xl text-sm text-muted-foreground">{{ t('inventorySettingsIntro') }}</p>

    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-if="saved" class="mt-4" kind="status" :message="saved" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

    <form v-if="optionsLoaded && settings" class="mt-6 max-w-2xl space-y-6" data-testid="inventory-settings-form" @submit.prevent="save">
      <div>
        <label class="text-sm font-medium" for="inventory-costing">{{ t('inventoryCostingMethod') }}</label>
        <select
          id="inventory-costing"
          v-model="costingMethod"
          data-testid="inventory-costing"
          class="ui-field mt-1"
          :disabled="!settings.can_change_costing_method"
        >
          <option value="weighted_average">{{ t('inventoryCostingWeightedAverage') }}</option>
          <option value="fifo">{{ t('inventoryCostingFIFO') }}</option>
        </select>
        <p v-if="!settings.can_change_costing_method" class="mt-1 text-xs text-amber-700">
          {{ t('inventoryCostingLocked') }}
        </p>
        <p v-else class="mt-1 text-xs text-muted-foreground">{{ t('inventoryCostingHint') }}</p>
      </div>

      <div>
        <label class="text-sm font-medium" for="inventory-default-asset">{{ t('inventoryDefaultAssetAccount') }}</label>
        <select
          id="inventory-default-asset"
          v-model.number="assetAccount"
          data-testid="inventory-default-asset"
          class="ui-field mt-1"
        >
          <option :value="0">{{ t('inventoryAccountNone') }}</option>
          <option v-for="row in assetAccounts" :key="row.id" :value="row.id">{{ accountLabel(row) }}</option>
        </select>
      </div>

      <div>
        <label class="text-sm font-medium" for="inventory-default-cogs">{{ t('inventoryDefaultCogsAccount') }}</label>
        <select
          id="inventory-default-cogs"
          v-model.number="cogsAccount"
          data-testid="inventory-default-cogs"
          class="ui-field mt-1"
        >
          <option :value="0">{{ t('inventoryAccountNone') }}</option>
          <option v-for="row in cogsAccounts" :key="row.id" :value="row.id">{{ accountLabel(row) }}</option>
        </select>
      </div>

      <button
        type="submit"
        data-testid="inventory-settings-save"
        class="ui-button ui-button-primary"
        :disabled="saving"
      >
        {{ saving ? t('working') : t('save') }}
      </button>
    </form>
    </SettingsLayout>
  </AppShell>
</template>
