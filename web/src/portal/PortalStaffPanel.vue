<script setup lang="ts">
import UiBadge from '@/components/ui/UiBadge.vue'
import UiModal from '@/components/ui/UiModal.vue'
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { cachedMe } from '@/auth/session'
import {
  createPortalStaffApi,
  PortalStaffApiError,
  type PortalStaffApi,
  type PortalStaffStatus,
} from './staffApi'

const props = defineProps<{
  slug: string
  contact: {
    id: number
    display_name: string
    email: string
    active: boolean
    is_customer: boolean
  }
  api?: PortalStaffApi
}>()

const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const api = computed(() => props.api ?? createPortalStaffApi())

const status = ref<PortalStaffStatus | null>(null)
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const confirmingRevoke = ref(false)

const today = new Date()
const start = ref(`${today.getFullYear()}-01-01`)
const end = ref(localDate(today))
const message = ref('')
const statementTo = ref('')
const statementCc = ref('')
const statementCcSelf = ref(false)
const sentNotice = ref('')

let generation = 0

const statusLabel = computed(() => {
  switch (status.value?.status) {
    case 'active':
      return t('portalStaffStatusActive')
    case 'reconciliation':
      return t('portalStaffStatusReconciliation')
    case 'revoked':
      return t('portalStaffStatusRevoked')
    default:
      return t('portalStaffStatusNone')
  }
})

function localDate(date: Date): string {
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${date.getFullYear()}-${month}-${day}`
}

async function load(): Promise<void> {
  const current = ++generation
  loading.value = true
  error.value = ''
  try {
    const result = await api.value.status(props.slug, props.contact.id)
    if (current === generation) {
      status.value = result
    }
  } catch {
    if (current === generation) {
      error.value = t('portalStaffError')
    }
  } finally {
    if (current === generation) {
      loading.value = false
    }
  }
}

async function invite(): Promise<void> {
  busy.value = true
  error.value = ''
  notice.value = ''
  confirmingRevoke.value = false
  try {
    const result = await api.value.invite(props.slug, props.contact.id)
    notice.value = result.sent ? t('portalStaffInvited') : t('portalStaffInvitedNoMail')
    await load()
  } catch (err) {
    error.value = err instanceof PortalStaffApiError && err.status === 409
      ? t('portalStaffStatusReconciliation')
      : t('portalStaffError')
  } finally {
    busy.value = false
  }
}

async function revoke(): Promise<void> {
  if (!confirmingRevoke.value) {
    confirmingRevoke.value = true
    return
  }
  busy.value = true
  error.value = ''
  notice.value = ''
  confirmingRevoke.value = false
  try {
    await api.value.revoke(props.slug, props.contact.id)
    notice.value = t('portalStaffRevoked')
    await load()
  } catch {
    error.value = t('portalStaffError')
  } finally {
    busy.value = false
  }
}

async function sendStatement(): Promise<void> {
  busy.value = true
  error.value = ''
  sentNotice.value = ''
  try {
    const cc = statementCc.value.trim()
    const self = cachedMe('staff')?.email ?? ''
    const ccValue = statementCcSelf.value && self && !statementTo.value.toLowerCase().includes(self.toLowerCase()) && !cc.toLowerCase().includes(self.toLowerCase())
      ? (cc ? `${cc}, ${self}` : self)
      : cc
    const result = await api.value.sendStatement(props.slug, props.contact.id, {
      ...(statementTo.value.trim() ? { to: statementTo.value.trim() } : {}),
      ...(ccValue ? { cc: ccValue } : {}),
      start: start.value,
      end: end.value,
      message: message.value,
      type: 'activity',
    })
    sentNotice.value = result.sent ? t('portalStaffStatementSent') : t('portalStaffStatementSkipped')
  } catch {
    error.value = t('portalStaffError')
  } finally {
    busy.value = false
  }
}

onMounted(load)
watch(() => [props.slug, props.contact.id], load)
</script>

<template>
  <UiModal :open="true" :label="t('portalStaffTitle')" class="max-w-lg" @close="emit('close')">
    <section data-testid="portal-staff-panel" class="p-5 sm:p-6">
      <div class="flex items-start justify-between gap-3">
        <div>
          <h2 id="portal-staff-heading" class="text-lg font-semibold">{{ t('portalStaffTitle') }}</h2>
          <p class="mt-1 text-sm text-muted-foreground">{{ contact.display_name }}</p>
        </div>
        <button type="button" class="text-sm text-primary underline-offset-2 hover:underline" data-testid="portal-staff-close" @click="emit('close')">
          {{ t('portalStaffClose') }}
        </button>
      </div>

      <p v-if="loading" class="mt-4 text-sm text-muted-foreground" data-testid="portal-staff-loading">{{ t('loading') }}</p>
      <template v-else-if="status">
        <dl class="mt-4 grid gap-2 text-sm sm:grid-cols-2">
          <div>
            <dt class="text-muted-foreground">{{ t('portalStaffStatus') }}</dt>
            <dd class="mt-0.5" data-testid="portal-staff-status">
              <UiBadge :tone="status.status === 'active' ? 'positive' : status.status === 'reconciliation' ? 'warning' : status.status === 'revoked' ? 'danger' : 'neutral'">
                {{ statusLabel }}
              </UiBadge>
            </dd>
          </div>
          <div>
            <dt class="text-muted-foreground">{{ t('email') }}</dt>
            <dd class="mt-0.5" data-testid="portal-staff-email">{{ status.email || '—' }}</dd>
          </div>
        </dl>
        <p v-if="status.reconciliation_reason" class="mt-2 text-sm text-muted-foreground" data-testid="portal-staff-reason">
          {{ status.reconciliation_reason }}
        </p>
        <p class="mt-2 text-xs text-muted-foreground">{{ t('portalStaffEligibleHint') }}</p>
        <p class="mt-1 text-xs text-muted-foreground">{{ t('portalStaffPaymentsNote') }}</p>
        <p v-if="!status.eligible" class="mt-2 text-sm text-destructive" data-testid="portal-staff-ineligible">
          {{ t('portalStaffNotEligible') }}
        </p>

        <div class="mt-4 flex flex-wrap gap-2">
          <button
            type="button"
            class="ui-button ui-button-primary ui-button-sm"
            :disabled="busy || !status.eligible"
            data-testid="portal-staff-invite"
            @click="invite"
          >
            {{ t('portalStaffInvite') }}
          </button>
          <button
            v-if="status.status === 'active' || status.status === 'reconciliation'"
            type="button"
            class="ui-button ui-button-sm"
            :class="confirmingRevoke ? 'ui-button-danger' : 'ui-button-outline'"
            :disabled="busy"
            data-testid="portal-staff-revoke"
            @click="revoke"
          >
            {{ confirmingRevoke ? t('portalStaffConfirmRevoke') : t('portalStaffRevoke') }}
          </button>
        </div>

        <p v-if="notice" class="mt-3 text-sm" data-testid="portal-staff-notice">{{ notice }}</p>
        <p v-if="error" class="mt-3 text-sm text-destructive" data-testid="portal-staff-error">{{ error }}</p>

        <div class="mt-6 border-t border-border pt-4">
          <h3 class="text-sm font-semibold">{{ t('portalStaffEmailStatement') }}</h3>
          <div class="mt-2 grid gap-2 sm:grid-cols-2">
            <label class="grid gap-1 text-xs text-muted-foreground" for="portal-staff-start">
              <span>{{ t('portalStatementStart') }}</span>
              <input id="portal-staff-start" v-model="start" class="ui-field text-sm" type="date" data-testid="portal-staff-start" />
            </label>
            <label class="grid gap-1 text-xs text-muted-foreground" for="portal-staff-end">
              <span>{{ t('portalStatementEnd') }}</span>
              <input id="portal-staff-end" v-model="end" class="ui-field text-sm" type="date" data-testid="portal-staff-end" />
            </label>
          </div>
          <div class="mt-2 grid gap-2 sm:grid-cols-2">
            <label class="grid gap-1 text-xs text-muted-foreground" for="portal-staff-to">
              <span>To</span>
              <input id="portal-staff-to" v-model="statementTo" class="ui-field text-sm" type="text" data-testid="portal-staff-to" />
            </label>
            <label class="grid gap-1 text-xs text-muted-foreground" for="portal-staff-cc">
              <span>CC</span>
              <input id="portal-staff-cc" v-model="statementCc" class="ui-field text-sm" type="text" data-testid="portal-staff-cc" />
            </label>
          </div>
          <label class="mt-2 flex items-center gap-2 text-xs text-muted-foreground">
            <input v-model="statementCcSelf" type="checkbox" data-testid="portal-staff-cc-self">
            CC my business email
          </label>
          <label class="mt-2 grid gap-1 text-xs text-muted-foreground" for="portal-staff-message">
            <span>{{ t('portalStaffMessage') }}</span>
            <textarea id="portal-staff-message" v-model="message" class="ui-field text-sm" rows="2" data-testid="portal-staff-message" />
          </label>
          <div class="mt-3 flex items-center gap-3">
            <button
              type="button"
              class="ui-button ui-button-outline ui-button-sm"
              :disabled="busy"
              data-testid="portal-staff-send-statement"
              @click="sendStatement"
            >
              {{ t('portalStaffSend') }}
            </button>
            <p v-if="sentNotice" class="text-sm" data-testid="portal-staff-sent">{{ sentNotice }}</p>
          </div>
        </div>
      </template>
      <p v-else class="mt-4 text-sm text-destructive" data-testid="portal-staff-error">{{ error || t('portalStaffError') }}</p>
    </section>
  </UiModal>
</template>
