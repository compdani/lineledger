<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import AppShell from '@/components/AppShell.vue'
import SettingsLayout from '@/components/SettingsLayout.vue'
import Notice from '@/components/Notice.vue'
import {
  inboxEmailApi,
  InboxEmailApiError,
  type InboxEmailApi,
  type InboxEmailSettings,
} from '@/settings/inboxEmailApi'

const props = defineProps<{ api?: InboxEmailApi }>()
const api = props.api ?? inboxEmailApi
const { t } = useI18n()

const settings = ref<InboxEmailSettings | null>(null)
const loading = ref(true)
const busy = ref(false)
const errorText = ref('')
const statusText = ref('')
const inboundEnabled = ref(false)
const ocrEnabled = ref(false)

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    settings.value = await api.get()
    inboundEnabled.value = settings.value.inbound_enabled
    ocrEnabled.value = settings.value.ocr_enabled
  } catch (error) {
    errorText.value = error instanceof InboxEmailApiError ? error.message : t('inboxEmailLoadError')
  } finally {
    loading.value = false
  }
}

async function saveInbound(): Promise<void> {
  busy.value = true
  errorText.value = ''
  try {
    settings.value = await api.saveInbound(inboundEnabled.value)
    statusText.value = t('inboxEmailSaved')
  } catch (error) {
    errorText.value = error instanceof InboxEmailApiError ? error.message : t('inboxEmailSaveError')
  } finally {
    busy.value = false
  }
}

async function rotate(): Promise<void> {
  if (!window.confirm(t('inboxEmailRotateConfirm'))) return
  busy.value = true
  errorText.value = ''
  try {
    settings.value = await api.rotate()
    statusText.value = t('inboxEmailRotated')
  } catch (error) {
    errorText.value = error instanceof InboxEmailApiError ? error.message : t('inboxEmailSaveError')
  } finally {
    busy.value = false
  }
}

async function saveOcr(): Promise<void> {
  busy.value = true
  errorText.value = ''
  try {
    settings.value = await api.saveOcr(ocrEnabled.value)
    statusText.value = t('inboxEmailOcrSaved')
  } catch (error) {
    errorText.value = error instanceof InboxEmailApiError ? error.message : t('inboxEmailSaveError')
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <AppShell>
    <SettingsLayout>
    <section class="w-full">
      <h2 class="text-base font-semibold">{{ t('inboxEmailHeading') }}</h2>
      <p class="mb-6 text-sm text-muted-foreground">{{ t('inboxEmailIntro') }}</p>

      <Notice v-if="errorText" kind="error" :message="errorText" />
      <Notice v-if="statusText" kind="status" :message="statusText" />
      <p v-if="loading" class="text-sm text-muted-foreground">{{ t('loading') }}</p>

      <div v-else-if="settings && settings.company === null" class="rounded-md border border-border px-3 py-2 text-sm">
        {{ t('inboxEmailSelectCompany') }}
      </div>

      <div v-else-if="settings" class="max-w-2xl space-y-8">
        <section class="space-y-3">
          <label class="flex items-start gap-3">
            <input v-model="inboundEnabled" type="checkbox" class="mt-1" data-testid="inbound-enabled" />
            <span>
              <span class="block font-medium">{{ t('inboxEmailAccept') }}</span>
              <span class="block text-sm text-muted-foreground">{{ t('inboxEmailAcceptHint') }}</span>
            </span>
          </label>

          <div v-if="settings.forwarding_address">
            <label class="mb-1 block text-sm font-medium" for="forwarding-address">{{ t('inboxEmailForwardingAddress') }}</label>
            <input
              id="forwarding-address"
              readonly
              :value="settings.forwarding_address"
              class="ui-field font-mono text-sm"
              data-testid="forwarding-address"
              @focus="($event.target as HTMLInputElement).select()"
            />
            <p class="mt-1 text-xs text-muted-foreground">{{ t('inboxEmailForwardingHint') }}</p>
          </div>
          <p v-else-if="inboundEnabled && !settings.inbound_domain_configured" class="rounded-md border border-border bg-muted px-3 py-2 text-sm">
            {{ t('inboxEmailNoDomain') }}
          </p>

          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              class="ui-button ui-button-primary"
              :disabled="busy"
              data-testid="save-inbound"
              @click="saveInbound"
            >
              {{ t('save') }}
            </button>
            <button
              v-if="settings.forwarding_address"
              type="button"
              class="ui-button ui-button-outline"
              :disabled="busy"
              data-testid="rotate-token"
              @click="rotate"
            >
              {{ t('inboxEmailRotate') }}
            </button>
          </div>
        </section>

        <hr class="border-border" />

        <section class="space-y-3">
          <label class="flex items-start gap-3">
            <input v-model="ocrEnabled" type="checkbox" class="mt-1" data-testid="ocr-enabled" />
            <span>
              <span class="block font-medium">{{ t('inboxEmailReadReceipts') }}</span>
              <span class="block text-sm text-muted-foreground">{{ t('inboxEmailReadReceiptsHint') }}</span>
            </span>
          </label>
          <button
            type="button"
            class="ui-button ui-button-primary"
            :disabled="busy"
            data-testid="save-ocr"
            @click="saveOcr"
          >
            {{ t('save') }}
          </button>
        </section>
      </div>
    </section>
    </SettingsLayout>
  </AppShell>
</template>
