<script setup lang="ts">
import UiPageHeader from '@/components/ui/UiPageHeader.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { formatCents } from '@/accounting/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import {
  reminderMessage,
  remindersApi,
  type ReminderList,
  type RemindersApi,
} from '@/reminders/api'

const props = defineProps<{ api?: RemindersApi }>()
const api = props.api ?? remindersApi

const { t } = useI18n()
const route = useRoute()
const slug = computed(() => (typeof route.params.company === 'string' ? route.params.company : ''))

const list = ref<ReminderList | null>(null)
const showOptedOut = ref(false)
const loading = ref(true)
const loadError = ref('')
const busyId = ref<number | null>(null)
const actionError = ref('')
const actionNotice = ref('')

async function load(): Promise<void> {
  if (!slug.value) return
  loading.value = true
  loadError.value = ''
  try {
    list.value = await api.list(slug.value, showOptedOut.value)
  } catch (error) {
    loadError.value = reminderMessage(error)
    list.value = null
  } finally {
    loading.value = false
  }
}

async function run(invoiceId: number, action: () => Promise<string | null>): Promise<void> {
  if (busyId.value !== null) return
  busyId.value = invoiceId
  actionError.value = ''
  actionNotice.value = ''
  try {
    const notice = await action()
    if (notice) actionNotice.value = notice
    await load()
  } catch (error) {
    actionError.value = reminderMessage(error)
  } finally {
    busyId.value = null
  }
}

function sendNow(invoiceId: number): void {
  void run(invoiceId, async () => {
    const result = await api.send(slug.value, invoiceId)
    return result.queued ? t('remindersSent') : t('remindersAlreadyQueued')
  })
}

function snooze(invoiceId: number): void {
  void run(invoiceId, async () => {
    await api.snooze(slug.value, invoiceId)
    return t('remindersSnoozed')
  })
}

function disableContact(contactId: number): void {
  void run(contactId, async () => {
    await api.disableContact(slug.value, contactId)
    return t('remindersContactDisabled')
  })
}

function dueLabel(item: { days_overdue: number }): string {
  if (item.days_overdue > 0) return t('remindersDaysOverdue', { count: item.days_overdue })
  if (item.days_overdue < 0) return t('remindersDaysUntil', { count: Math.abs(item.days_overdue) })
  return t('remindersDueToday')
}

async function toggleOptedOut(): Promise<void> {
  await load()
}

watch(
  () => route.params.company,
  () => {
    void load()
  },
)

onMounted(load)
</script>

<template>
  <AppShell>
    <RouterLink :to="`/${slug}/sales/invoices`" class="mb-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:underline"><UiIcon name="chevron-left" />Invoices</RouterLink>
    <UiPageHeader :title="t('remindersTitle')" :description="t('remindersIntro')">
      <label class="flex items-center gap-2 text-sm">
        <input
          v-model="showOptedOut"
          type="checkbox"
          data-testid="reminders-show-opted-out"
          @change="toggleOptedOut"
        />
        {{ t('remindersShowOptedOut') }}
      </label>
    </UiPageHeader>

    <Notice v-if="loadError" class="mt-4" kind="error" :message="loadError" />
    <Notice v-if="actionError" class="mt-4" kind="error" :message="actionError" />
    <Notice v-if="actionNotice" class="mt-4" kind="status" :message="actionNotice" />

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground">{{ t('remindersLoading') }}</p>

    <p
      v-else-if="list && !list.items.length"
      class="mt-6 rounded-lg border border-border bg-card px-4 py-6 text-sm text-muted-foreground"
      data-testid="reminders-empty"
    >
      {{ t('remindersEmpty') }}
    </p>

    <div v-else-if="list" class="mt-6 ui-card overflow-x-auto">
      <table class="ui-table" data-testid="reminders-table">
        <thead class="bg-muted">
          <tr>
            <th class="px-3 py-2 font-medium">{{ t('remindersInvoice') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('remindersCustomer') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('remindersDue') }}</th>
            <th class="px-3 py-2 text-right font-medium">{{ t('remindersBalance') }}</th>
            <th class="px-3 py-2 font-medium">{{ t('remindersReminder') }}</th>
            <th class="px-3 py-2 text-right font-medium">{{ t('remindersActions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in list.items" :key="item.invoice_id" class="border-t border-border" data-testid="reminder-row">
            <td class="px-3 py-2 font-mono">
              <RouterLink :to="`/${slug}/sales/invoices/${item.invoice_id}`" class="text-primary hover:underline whitespace-nowrap">{{ item.invoice_no }}</RouterLink>
            </td>
            <td class="px-3 py-2">
              {{ item.contact_name }}
              <UiBadge v-if="!item.reminder_emails_enabled" class="ml-2 rounded bg-muted px-1.5 py-0.5 text-xs" data-testid="reminder-opted-out">
                {{ t('remindersOff') }}
              </UiBadge>
            </td>
            <td class="whitespace-nowrap px-3 py-2">
              {{ item.due_date }}
              <span class="text-muted-foreground">({{ dueLabel(item) }})</span>
            </td>
            <td class="px-3 py-2 text-right font-mono tabular-nums">{{ formatCents(item.balance_cents) }}</td>
            <td class="px-3 py-2">
              <span class="block">{{ item.subject }}</span>
              <span v-if="item.last_reminder_at" class="block text-xs text-muted-foreground">
                {{ t('remindersLastSent', { date: item.last_reminder_at }) }}
              </span>
            </td>
            <td class="px-3 py-2">
              <div class="flex flex-wrap justify-end gap-2">
                <button
                  type="button"
                  class="ui-button ui-button-primary ui-button-sm"
                  :disabled="busyId !== null"
                  data-testid="reminder-send"
                  @click="sendNow(item.invoice_id)"
                >
                  {{ t('remindersSendNow') }}
                </button>
                <button
                  type="button"
                  class="rounded-md border border-border px-2 py-1 text-xs"
                  :disabled="busyId !== null"
                  data-testid="reminder-snooze"
                  @click="snooze(item.invoice_id)"
                >
                  {{ t('remindersSkip') }}
                </button>
                <button
                  v-if="item.reminder_emails_enabled"
                  type="button"
                  class="rounded-md border border-border px-2 py-1 text-xs"
                  :disabled="busyId !== null"
                  data-testid="reminder-mute"
                  @click="disableContact(item.contact_id)"
                >
                  {{ t('remindersTurnOff') }}
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </AppShell>
</template>
