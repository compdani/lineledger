<script setup lang="ts">
import { navigationUpdatedEvent } from '@/workspace/api'
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { adminApi, adminMessage, type AdminApi, type SupportThread } from '@/admin/api'
import AppShell from '@/components/AppShell.vue'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { formatRelativeTime } from '@/format'

const props = defineProps<{ api?: AdminApi }>()
const api = props.api ?? adminApi
const { t } = useI18n()
const route = useRoute()

const thread = ref<SupportThread | null>(null)
const reply = ref('')
const loading = ref(true)
const error = ref('')
const notice = ref('')
const sending = ref(false)
const id = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    thread.value = await api.myTicket(id.value)
    window.dispatchEvent(new Event(navigationUpdatedEvent))
  } catch (err) {
    error.value = adminMessage(err)
  } finally {
    loading.value = false
  }
}

async function send(): Promise<void> {
  if (!reply.value.trim()) return
  sending.value = true
  error.value = ''
  notice.value = ''
  try {
    thread.value = await api.myReply(id.value, reply.value)
    window.dispatchEvent(new Event(navigationUpdatedEvent))
    reply.value = ''
    notice.value = t('adminReplySent')
  } catch (err) {
    error.value = adminMessage(err)
  } finally {
    sending.value = false
  }
}
</script>

<template>
  <AppShell>
    <section class="mx-auto max-w-3xl">
    <RouterLink :to="{ name: 'support' }" class="ui-button ui-button-ghost ui-button-sm"><UiIcon name="chevron-left" /> {{ t('adminBackToTickets') }}</RouterLink>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-if="notice" class="mt-4" kind="status" :message="notice" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

    <template v-if="thread">
      <div class="mt-4 flex flex-wrap items-start justify-between gap-2">
        <div>
          <h1 class="text-2xl font-semibold">{{ thread.ticket.subject }}</h1>
          <p class="mt-1 text-sm text-muted-foreground">Ticket #{{ thread.ticket.id }}</p>
        </div>
        <div class="flex gap-2">
          <UiBadge :tone="thread.ticket.type === 'bug' ? 'danger' : thread.ticket.type === 'feature' ? 'info' : 'neutral'">{{ thread.ticket.type_label }}</UiBadge>
          <UiBadge :tone="thread.ticket.status === 'open' ? 'warning' : thread.ticket.status === 'answered' ? 'info' : thread.ticket.status === 'resolved' ? 'positive' : 'neutral'">{{ thread.ticket.status_label }}</UiBadge>
        </div>
      </div>

      <div class="mt-6 space-y-4" data-testid="ticket-thread">
        <div v-for="message in thread.messages" :key="message.id" class="flex" :class="message.from_admin ? 'justify-start' : 'justify-end'">
          <div class="max-w-[85%] rounded-lg border border-border px-4 py-3" :class="message.from_admin ? 'bg-muted' : 'bg-primary/5'">
            <p class="mb-1 text-xs text-muted-foreground">
              <span class="font-medium text-foreground">{{ message.from_admin ? t('adminSupportName') : message.author_name || t('adminYou') }}</span>
              · <span :title="message.created_at">{{ formatRelativeTime(message.created_at) }}</span>
            </p>
            <p class="whitespace-pre-wrap wrap-anywhere text-sm">{{ message.body }}</p>
          </div>
        </div>
      </div>

      <form class="mt-6 rounded-lg border border-border p-4" @submit.prevent="send">
        <label class="block text-sm">{{ t('adminAddReply') }}
          <textarea v-model="reply" rows="4" required class="ui-field mt-1 block" data-testid="reply-body" />
        </label>
        <button type="submit" class="ui-button ui-button-primary mt-3 ml-auto flex" :disabled="sending" data-testid="reply-submit">
          {{ t('adminSendReply') }}
        </button>
      </form>
    </template>
    </section>
  </AppShell>
</template>
