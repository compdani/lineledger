<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { formatCents } from '@/accounting/api'
import Notice from '@/components/Notice.vue'
import UiIcon from '@/components/ui/UiIcon.vue'
import { stripeRequest } from '@/stripe/api'
import { createPortalApi, type PortalApi, type PortalInvoiceListResponse } from './api'

const props = defineProps<{ slug: string; api?: PortalApi }>()
const state = ref<PortalInvoiceListResponse | null>(null)
const loading = ref(true)
const busy = ref(false)
const error = ref('')
const router = useRouter()

async function load(): Promise<void> {
  try {
    state.value = await (props.api ?? createPortalApi('customer')).listCustomerInvoices(props.slug)
    if (state.value.total_due_cents <= 0) {
      await router.replace({ name: 'customer-home', params: { company: props.slug } })
    }
  } catch {
    error.value = 'Couldn’t load your open invoice balance.'
  } finally {
    loading.value = false
  }
}

async function pay(): Promise<void> {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const { url } = await stripeRequest<{ url: string }>('customer', `/pay/${encodeURIComponent(props.slug)}/pay`, 'POST', {})
    window.location.assign(url)
  } catch (err) {
    await load()
    error.value = err instanceof Error ? err.message : 'Couldn’t start the payment. Please try again later.'
    busy.value = false
  }
}
onMounted(load)
</script>

<template>
  <section class="flex flex-col gap-6">
    <div class="flex flex-wrap items-center justify-between gap-4">
      <h1 class="text-2xl font-semibold">Pay your balance</h1>
      <RouterLink :to="{ name: 'customer-home', params: { company: slug } }" class="ui-button ui-button-ghost ui-button-sm">
        <UiIcon name="arrow-left" />
        Back
      </RouterLink>
    </div>
    <Notice v-if="error" kind="error" :message="error" />
    <p v-if="loading" class="text-sm text-muted-foreground" role="status">Loading your balance…</p>
    <template v-else-if="state">
      <div v-if="state.payments_enabled && (state.payable_cents ?? 0) > 0" class="ui-card space-y-4 p-5">
        <p class="text-sm">Paying <span class="font-mono text-base font-semibold tabular-nums">{{ formatCents(state.payable_cents ?? 0) }} USD</span></p>
        <button
          type="button"
          class="ui-button ui-button-primary"
          :disabled="busy"
          @click="pay"
        >
          <UiIcon name="credit-card" />
          {{ busy ? 'Opening Stripe…' : 'Continue to Stripe' }}
        </button>
      </div>
      <p v-else class="text-sm text-muted-foreground">Online payments unavailable</p>
      <div v-if="state.payment_instructions" class="ui-card p-5">
        <h2 class="text-sm font-semibold">How to pay</h2>
        <p class="mt-2 whitespace-pre-line text-sm text-muted-foreground">{{ state.payment_instructions }}</p>
      </div>
    </template>
  </section>
</template>
