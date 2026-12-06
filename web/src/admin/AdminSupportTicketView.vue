<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import AdminLayout from '@/admin/AdminLayout.vue'
import { adminApi, adminMessage, isStepUpRequired, type AdminApi, type SupportThread } from '@/admin/api'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { formatRelativeTime } from '@/format'

const props = defineProps<{ api?: AdminApi; support?: boolean }>()
const api = props.api ?? adminApi
const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const thread = ref<SupportThread | null>(null)
const reply = ref('')
const loading = ref(true)
const error = ref('')
const notice = ref('')
const sending = ref(false)

const id = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
const admin = computed(() => props.support !== true)

onMounted(load)

function typeTone(type: string): 'danger' | 'info' | 'neutral' {
  if (type === 'bug') return 'danger'
  if (type === 'feature') return 'info'
  return 'neutral'
}

function statusTone(state: string): 'warning' | 'info' | 'positive' | 'neutral' {
  if (state === 'open') return 'warning'
  if (state === 'answered') return 'info'
  if (state === 'resolved') return 'positive'
  return 'neutral'
}

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    thread.value = admin.value ? await api.supportTicket(id.value) : await api.myTicket(id.value)
  } catch (err) {
    if (admin.value && isStepUpRequired(err)) {
      await router.replace({ name: 'admin-confirm-password', query: { from: route.fullPath } })
      return
    }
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
    thread.value = admin.value ? await api.supportReply(id.value, reply.value) : await api.myReply(id.value, reply.value)
    reply.value = ''
    notice.value = t('adminReplySent')
  } catch (err) {
    error.value = adminMessage(err)
  } finally {
    sending.value = false
  }
}

async function resolve(): Promise<void> {
  error.value = ''
  notice.value = ''
  try {
    thread.value = await api.resolveTicket(id.value)
    notice.value = t('adminTicketResolved')
  } catch (err) {
    error.value = adminMessage(err)
  }
}
</script>

<template>
  <AdminLayout>
    <div class="max-w-3xl">
      <RouterLink :to="{ name: admin ? 'admin-support' : 'support' }" class="ui-button ui-button-ghost ui-button-sm">
        <UiIcon name="chevron-left" /> {{ t('adminBackToTickets') }}
      </RouterLink>
      <Notice v-if="error" class="mt-4" kind="error" :message="error" />
      <Notice v-if="notice" class="mt-4" kind="status" :message="notice" />
      <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

      <template v-if="thread">
        <div class="mt-4 flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 class="text-xl font-semibold">{{ thread.ticket.subject }}</h2>
            <p class="mt-1 text-sm text-muted-foreground">
              Ticket #{{ thread.ticket.id }}
              <span v-if="thread.ticket.company_name"> · {{ thread.ticket.company_name }}</span>
              <span v-if="admin"> · {{ thread.ticket.user_name }} ({{ thread.ticket.user_email }})</span>
            </p>
            <div class="mt-2 flex flex-wrap items-center gap-2">
              <UiBadge :tone="typeTone(thread.ticket.type)">{{ thread.ticket.type_label }}</UiBadge>
              <UiBadge :tone="statusTone(thread.ticket.status)">{{ thread.ticket.status_label }}</UiBadge>
            </div>
          </div>
          <button v-if="admin && thread.ticket.status !== 'resolved'" type="button" class="ui-button ui-button-outline" data-testid="resolve-ticket" @click="resolve">
            <UiIcon name="check" /> {{ t('adminMarkResolved') }}
          </button>
        </div>

        <div class="mt-6 space-y-4" data-testid="ticket-thread">
          <div v-for="message in thread.messages" :key="message.id" class="flex" :class="message.from_admin ? 'justify-end' : 'justify-start'">
            <div class="max-w-[85%] rounded-lg border border-border px-4 py-3" :class="message.from_admin ? 'bg-primary/5' : 'bg-muted'">
              <p class="mb-1 text-xs text-muted-foreground">
                <span class="font-medium text-foreground">{{ message.from_admin ? t('adminSupportName') : message.author_name || t('adminYou') }}</span>
                · <span :title="message.created_at">{{ formatRelativeTime(message.created_at) }}</span>
              </p>
              <p class="whitespace-pre-wrap wrap-anywhere text-sm">{{ message.body }}</p>
            </div>
          </div>
        </div>

        <form class="ui-card mt-6 bg-card p-4" @submit.prevent="send">
          <label class="block text-sm font-medium">{{ admin ? t('adminReplyTo', { name: thread.ticket.user_name }) : t('adminAddReply') }}
            <textarea v-model="reply" rows="4" required class="ui-field mt-1 block" data-testid="reply-body" />
          </label>
          <div class="mt-3 flex justify-end">
            <button type="submit" class="ui-button ui-button-primary" :disabled="sending" data-testid="reply-submit">
              {{ t('adminSendReply') }}
            </button>
          </div>
        </form>
      </template>
    </div>
  </AdminLayout>
</template>
