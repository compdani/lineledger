<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import AdminLayout from '@/admin/AdminLayout.vue'
import { adminApi, adminMessage, isStepUpRequired, type AdminApi, type SupportTicket } from '@/admin/api'
import Notice from '@/components/Notice.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { formatRelativeTime } from '@/format'

const props = defineProps<{ api?: AdminApi }>()
const api = props.api ?? adminApi
const { t } = useI18n()
const router = useRouter()

const tickets = ref<SupportTicket[]>([])
const total = ref(0)
const page = ref(1)
const perPage = ref(25)
const q = ref('')
const status = ref('all')
const loading = ref(true)
const error = ref('')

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
    const result = await api.support({ q: q.value, status: status.value, page: page.value })
    tickets.value = result.tickets
    total.value = result.total
    perPage.value = result.per_page
  } catch (err) {
    if (isStepUpRequired(err)) {
      await router.replace({ name: 'admin-confirm-password', query: { from: '/admin/support' } })
      return
    }
    error.value = adminMessage(err)
  } finally {
    loading.value = false
  }
}

async function apply(): Promise<void> {
  page.value = 1
  await load()
}
</script>

<template>
  <AdminLayout>
    <h2 class="text-base font-semibold">{{ t('adminSupport') }}</h2>
    <p class="mt-1 text-sm text-muted-foreground">{{ t('adminSupportIntro') }}</p>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />

    <div class="mt-4 flex flex-wrap items-end gap-3">
      <input v-model="q" type="search" :placeholder="t('adminTicketSearch')" class="ui-field sm:max-w-sm" data-testid="ticket-search" @change="apply" />
      <select v-model="status" class="ui-field w-auto min-w-[140px]" data-testid="ticket-status" @change="apply">
        <option value="all">{{ t('adminAllStatuses') }}</option>
        <option value="open">{{ t('adminOpen') }}</option>
        <option value="answered">{{ t('adminAnswered') }}</option>
        <option value="resolved">{{ t('adminResolved') }}</option>
      </select>
    </div>

    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>
    <div v-else class="mt-4 overflow-x-auto rounded-lg border border-border bg-card">
      <table class="ui-table w-full text-sm">
        <thead class="bg-muted">
          <tr>
            <th class="px-4 py-2 text-left font-medium">{{ t('adminSubject') }}</th>
            <th class="px-4 py-2 text-left font-medium">{{ t('adminFrom') }}</th>
            <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('adminType') }}</th>
            <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('adminStatus') }}</th>
            <th class="whitespace-nowrap px-4 py-2 text-left font-medium">{{ t('adminUpdated') }}</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border">
          <tr v-for="ticket in tickets" :key="ticket.id" data-testid="admin-ticket-row">
            <td class="px-4 py-2">
              <RouterLink :to="{ name: 'admin-support-ticket', params: { id: ticket.id } }" class="font-medium text-accent-content hover:underline">
                {{ ticket.subject }}
              </RouterLink>
              <span v-if="ticket.unread" class="ml-2 inline-block size-2 rounded-full bg-amber-500" :title="t('adminUnreadReply')" />
            </td>
            <td class="px-4 py-2 text-muted-foreground">
              <div class="font-medium text-foreground">{{ ticket.user_name }}</div>
              <div class="text-xs">{{ ticket.company_name }}</div>
            </td>
            <td class="whitespace-nowrap px-4 py-2"><UiBadge :tone="typeTone(ticket.type)">{{ ticket.type_label }}</UiBadge></td>
            <td class="whitespace-nowrap px-4 py-2"><UiBadge :tone="statusTone(ticket.status)">{{ ticket.status_label }}</UiBadge></td>
            <td class="whitespace-nowrap px-4 py-2 text-muted-foreground" :title="ticket.last_activity_at">{{ formatRelativeTime(ticket.last_activity_at) }}</td>
          </tr>
          <tr v-if="!tickets.length"><td colspan="5" class="px-4 py-8 text-center text-muted-foreground">{{ t('adminNoTickets') }}</td></tr>
        </tbody>
      </table>
    </div>
    <div class="mt-4 flex items-center gap-3 text-sm">
      <button type="button" class="ui-button ui-button-outline ui-button-sm" :disabled="page <= 1" @click="page--; load()">{{ t('back') }}</button>
      <span class="text-muted-foreground">{{ page }} / {{ Math.max(1, Math.ceil(total / perPage)) }}</span>
      <button type="button" class="ui-button ui-button-outline ui-button-sm" :disabled="page * perPage >= total" @click="page++; load()">{{ t('adminNext') }}</button>
    </div>
  </AdminLayout>
</template>
