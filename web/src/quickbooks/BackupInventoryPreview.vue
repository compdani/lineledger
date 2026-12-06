<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatCents } from '../accounting/api'
import UiPagination from '../components/ui/UiPagination.vue'
import type { QuickBooksBackupInventory } from './api'

const props = defineProps<{ inventory: QuickBooksBackupInventory }>()
const { t } = useI18n()

const unmapped = computed(() => Math.max(props.inventory.decoded_items - props.inventory.mapped_items, 0))
const conflicts = computed(() => props.inventory.conflicting_items + props.inventory.conflicting_companions)
const diagnostics = computed(() => [
  ['quickbooksBackupInventoryFractionalClosing', props.inventory.fractional_closing_quantities],
  ['quickbooksBackupInventoryFractionalMovement', props.inventory.fractional_movement_quantities],
  ['quickbooksBackupInventoryUnsupportedClosing', props.inventory.unsupported_closing_quantities],
  ['quickbooksBackupInventoryUnsupportedMovement', props.inventory.unsupported_movement_quantities],
  ['quickbooksBackupInventoryUnattributed', props.inventory.unattributed_asset_splits],
  ['quickbooksBackupInventoryUnclassified', props.inventory.unclassified_companions],
  ['quickbooksBackupInventoryUnknownItem', props.inventory.unknown_item_companions],
  ['quickbooksBackupInventoryConflicts', conflicts.value],
  ['quickbooksBackupInventoryUnmapped', unmapped.value],
].filter((entry) => Number(entry[1]) > 0))

const amount = formatCents
const pageSize = 25
const itemPage = ref(1)
const movementPage = ref(1)
const items = computed(() => props.inventory.items ?? [])
const movements = computed(() => props.inventory.movements ?? [])
const itemPages = computed(() => Math.max(1, Math.ceil(items.value.length / pageSize)))
const movementPages = computed(() => Math.max(1, Math.ceil(movements.value.length / pageSize)))
const visibleItems = computed(() => items.value.slice((itemPage.value - 1) * pageSize, itemPage.value * pageSize))
const visibleMovements = computed(() => movements.value.slice((movementPage.value - 1) * pageSize, movementPage.value * pageSize))
</script>

<template>
  <details class="min-w-0 rounded-md border border-border p-3 text-sm">
    <summary class="cursor-pointer font-medium">
      {{ t('quickbooksBackupInventoryTitle') }}
      <span class="font-normal text-muted-foreground"> · {{ t('quickbooksBackupInventoryCounts', {
        items: inventory.inventory_items, movements: inventory.movement_count, supplemental: inventory.supplemental_cost_entries,
      }) }}</span>
    </summary>
    <div class="mt-2 space-y-3">
      <p>{{ t('quickbooksBackupInventoryNotice') }}</p>
      <div class="text-muted-foreground">
        <p v-if="inventory.limited">{{ t('quickbooksBackupInventoryLimited') }}</p>
        <p>{{ t('quickbooksBackupInventoryCounts', {
          items: inventory.inventory_items,
          movements: inventory.movement_count,
          supplemental: inventory.supplemental_cost_entries,
        }) }}</p>
        <p>{{ t('quickbooksBackupInventoryClosing', { amount: amount(inventory.closing_asset_cents) }) }}</p>
        <p v-if="inventory.balances_verified">{{ t('quickbooksBackupInventoryVerified') }}</p>
        <p v-else>{{ t('quickbooksBackupInventoryUnconfirmed') }}</p>
        <p v-if="inventory.journal_incomplete">{{ t('quickbooksBackupInventoryJournalIncomplete') }}</p>
        <p v-if="inventory.samples_omitted">{{ t('quickbooksBackupInventorySamplesOmitted') }}</p>
        <p v-for="[key, count] in diagnostics" :key="key">{{ t(String(key), { count }) }}</p>
      </div>
      <template v-if="inventory.items?.length">
        <p>{{ t('quickbooksBackupInventoryItemsShown', { shown: inventory.items.length, total: inventory.decoded_items }) }}</p>
        <div class="min-w-0 overflow-x-auto">
          <table class="ui-table">
            <thead>
              <tr>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupInventoryItem') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupInventoryAccounts') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupInventoryQuantity') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupInventoryClosingValue') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupInventoryStatus') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="item in visibleItems" :key="item.id" class="border-t border-border">
                <th scope="row" class="px-3 py-2 text-left font-normal">
                  {{ item.name }}
                  <span class="block text-xs text-muted-foreground">{{ item.id }}</span>
                </th>
                <td class="px-3 py-2 text-xs">
                  <div>{{ t('quickbooksBackupInventoryIncomeAccount', { id: item.income_account_id }) }}</div>
                  <div>{{ t('quickbooksBackupInventoryAssetAccount', { id: item.asset_account_id }) }}</div>
                  <div>{{ t('quickbooksBackupInventoryCogsAccount', { id: item.cogs_account_id }) }}</div>
                </td>
                <td class="px-3 py-2 text-right tabular-nums">{{ item.closing_quantity }}</td>
                <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ amount(item.closing_asset_cents) }}</td>
                <td class="px-3 py-2">{{ t('quickbooksBackupInventoryStatus_' + item.balance_status) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <UiPagination v-if="itemPages > 1" class="justify-end" :page="itemPage" :pages="itemPages" :label="t('quickbooksBackupInventoryTitle')" @change="itemPage = $event" />
      </template>
      <template v-if="inventory.movements?.length">
        <p>{{ t('quickbooksBackupInventoryMovementsShown', { shown: inventory.movements.length, total: inventory.movement_count }) }}</p>
        <div class="min-w-0 overflow-x-auto">
          <table class="ui-table">
            <thead>
              <tr>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupInventoryItem') }}</th>
                <th scope="col" class="px-3 py-2">{{ t('quickbooksBackupInventoryAccounts') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupInventoryQuantity') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupInventoryDirect') }}</th>
                <th scope="col" class="px-3 py-2 text-right">{{ t('quickbooksBackupInventorySupplemental') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="movement in visibleMovements" :key="movement.split_id" class="border-t border-border">
                <th scope="row" class="px-3 py-2 text-left font-normal">{{ movement.item_id }}</th>
                <td class="px-3 py-2 text-xs">
                  <div>{{ t('quickbooksBackupInventoryJournalAccount', { id: movement.journal_account_id }) }}</div>
                  <div>{{ t('quickbooksBackupInventoryAssetAccount', { id: movement.asset_account_id }) }}</div>
                  <div>{{ t('quickbooksBackupInventoryCogsAccount', { id: movement.cogs_account_id }) }}</div>
                </td>
                <td class="px-3 py-2 text-right tabular-nums">{{ movement.quantity }}</td>
                <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ amount(movement.direct_asset_cents) }}</td>
                <td class="whitespace-nowrap px-3 py-2 text-right tabular-nums">{{ amount(movement.supplemental_asset_cents) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <UiPagination v-if="movementPages > 1" class="justify-end" :page="movementPage" :pages="movementPages" :label="t('quickbooksBackupInventoryMovementsShown', { shown: movements.length, total: inventory.movement_count })" @change="movementPage = $event" />
      </template>
    </div>
  </details>
</template>
