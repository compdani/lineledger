<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { adminApi, adminMessage, type AdminApi, type SupportTicket } from '@/admin/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import UiModal from '@/components/ui/UiModal.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { formatRelativeTime } from '@/format'

const props = defineProps<{ api?: AdminApi }>()
const api = props.api ?? adminApi
const { t } = useI18n()
const router = useRouter()

const tickets = ref<SupportTicket[]>([])
const loading = ref(true)
const error = ref('')
const showForm = ref(false)
const saving = ref(false)
const form = reactive({ subject: '', type: 'general', body: '' })

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    tickets.value = (await api.myTickets()).tickets
  } catch (err) {
    error.value = adminMessage(err)
  } finally {
    loading.value = false
  }
}

async function submit(): Promise<void> {
  saving.value = true
  error.value = ''
  try {
    const ticket = await api.openTicket({ subject: form.subject, type: form.type, body: form.body })
    form.subject = ''
    form.type = 'general'
    form.body = ''
    showForm.value = false
    await router.push({ name: 'support-ticket', params: { id: ticket.id } })
  } catch (err) {
    error.value = adminMessage(err)
    if (err instanceof Error && 'fields' in err) {
      const fields = (err as { fields?: Record<string, string[]> }).fields ?? {}
      const first = Object.values(fields)[0]?.[0]
      if (first) error.value = first
    }
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <AppShell>
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-2xl font-semibold">{{ t('supportTitle') }}</h1>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('supportIntro') }}</p>
      </div>
      <button type="button" class="ui-button ui-button-primary" data-testid="new-ticket" @click="showForm = true">
        <UiIcon name="plus" class="size-4" /> {{ t('supportNewTicket') }}
      </button>
    </div>

    <Notice v-if="error && !showForm" class="mt-4" kind="error" :message="error" />

    <UiModal :open="showForm" label="New support ticket" class="max-w-lg" @close="showForm = false">
    <form v-if="showForm" class="space-y-5 p-6" data-testid="ticket-form" @submit.prevent="submit">
      <div>
        <h2 class="text-lg font-semibold">New support ticket</h2>
        <p class="text-sm text-muted-foreground">Tickets are reviewed and typically answered within 24 hours.</p>
      </div>
      <Notice v-if="error" kind="error" :message="error" />
      <label class="block text-sm">{{ t('adminSubject') }}
        <input v-model="form.subject" required maxlength="150" autofocus class="ui-field mt-1" data-testid="ticket-subject" />
      </label>
      <label class="block text-sm">{{ t('adminType') }}
        <select v-model="form.type" class="ui-field mt-1" data-testid="ticket-type">
          <option value="general">{{ t('supportTypeGeneral') }}</option>
          <option value="bug">{{ t('supportTypeBug') }}</option>
          <option value="feature">{{ t('supportTypeFeature') }}</option>
        </select>
      </label>
      <label class="block text-sm">{{ t('supportHowCanWeHelp') }}
        <textarea v-model="form.body" rows="6" required maxlength="5000" class="ui-field mt-1" data-testid="ticket-body" />
      </label>
      <div class="flex justify-end gap-2">
        <button type="button" class="ui-button ui-button-outline" data-testid="ticket-cancel" @click="showForm = false">{{ t('cancel') }}</button>
        <button type="submit" class="ui-button ui-button-primary" :disabled="saving" data-testid="ticket-submit">
          {{ t('supportSubmit') }}
        </button>
      </div>
    </form>
    </UiModal>

    <p v-if="loading" class="mt-6 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>
    <div v-else-if="!tickets.length" class="mt-8 rounded-lg border border-dashed border-border py-16 text-center">
      <UiIcon name="lifebuoy" class="mx-auto size-8 text-muted-foreground" />
      <p class="mt-3 font-medium">{{ t('supportNoTickets') }}</p>
      <p class="mt-1 text-sm text-muted-foreground">{{ t('supportNoTicketsIntro') }}</p>
      <button type="button" class="ui-button ui-button-primary mt-4" data-testid="new-ticket-empty" @click="showForm = true">
        <UiIcon name="plus" class="size-4" /> {{ t('supportNewTicket') }}
      </button>
    </div>
    <ul v-else class="mt-6 divide-y divide-border rounded-lg border border-border" data-testid="ticket-list">
      <li v-for="ticket in tickets" :key="ticket.id">
        <RouterLink :to="{ name: 'support-ticket', params: { id: ticket.id } }" class="flex items-center gap-3 px-4 py-3 hover:bg-muted" data-testid="ticket-row">
          <span class="size-2 shrink-0 rounded-full" :class="ticket.unread ? 'bg-sky-500' : ''" :title="ticket.unread ? t('supportNewReply') : ''" />
          <span class="min-w-0 flex-1">
            <span class="block truncate font-medium">{{ ticket.subject }}</span>
            <span class="mt-0.5 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
              <UiBadge :tone="ticket.type === 'bug' ? 'danger' : ticket.type === 'feature' ? 'info' : 'neutral'">{{ ticket.type_label }}</UiBadge>
              <span class="whitespace-nowrap" :title="ticket.last_activity_at || ticket.created_at">Updated {{ formatRelativeTime(ticket.last_activity_at || ticket.created_at) }}</span>
            </span>
          </span>
          <UiBadge :tone="ticket.status === 'open' ? 'warning' : ticket.status === 'answered' ? 'info' : ticket.status === 'resolved' ? 'positive' : 'neutral'">{{ ticket.status_label }}</UiBadge>
        </RouterLink>
      </li>
    </ul>
  </AppShell>
</template>
