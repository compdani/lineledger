<script setup lang="ts">
import { ref, watch } from 'vue'
import Notice from '@/components/Notice.vue'
import { stripeRequest, type StripeStatus } from './api'

const props = defineProps<{ slug: string }>()
const state = ref<StripeStatus | null>(null)
const busy = ref(false)
const error = ref('')
let generation = 0

async function load(): Promise<void> {
  const current = ++generation
  state.value = null
  error.value = ''
  try {
    const next = await stripeRequest<StripeStatus>('staff', `/api/lineledger/companies/${encodeURIComponent(props.slug)}/stripe`)
    if (current === generation) state.value = next
  } catch {
    if (current === generation) error.value = 'Couldn’t load the Stripe connection.'
  }
}
watch(() => props.slug, load, { immediate: true })

async function connect(): Promise<void> {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const { url } = await stripeRequest<{ url: string }>('staff', `/${encodeURIComponent(props.slug)}/settings/stripe/connect`)
    window.location.assign(url)
  } catch (err) {
    error.value = err instanceof Error ? err.message : 'Couldn’t start the Stripe connection.'
    busy.value = false
  }
}

async function disconnect(): Promise<void> {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await stripeRequest('staff', `/${encodeURIComponent(props.slug)}/settings/stripe/disconnect`, 'DELETE')
    window.location.reload()
  } catch (err) {
    error.value = err instanceof Error ? err.message : 'Couldn’t disconnect Stripe.'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="mt-6 space-y-3 rounded-lg border border-border bg-card p-4 text-sm" aria-labelledby="stripe-settings-heading">
    <h2 id="stripe-settings-heading" class="text-base font-semibold">Online payments</h2>
    <Notice v-if="error" kind="error" :message="error" />
    <template v-if="state">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <p v-if="state.needs_attention" class="font-medium">Stripe connection needs attention</p>
          <p v-else-if="state.account_id" class="font-medium">Stripe connected</p>
          <p v-if="state.configured && state.needs_attention" class="text-muted-foreground">Card payments are paused until you reconnect Stripe.</p>
          <p v-else-if="!state.configured" class="text-muted-foreground">Stripe is unavailable on this installation.</p>
          <p v-else-if="state.account_id" class="text-muted-foreground">{{ state.account_id }}</p>
          <p v-else class="text-muted-foreground">Connect Stripe so customers can pay invoices by card.</p>
        </div>
        <div class="flex gap-2">
          <button
            v-if="state.configured && (!state.account_id || state.needs_attention)"
            type="button"
            class="rounded-md bg-primary px-3 py-2 font-medium text-primary-foreground disabled:opacity-60"
            :disabled="busy"
            @click="connect"
          >
            {{ state.needs_attention ? 'Reconnect Stripe' : 'Connect Stripe' }}
          </button>
          <button
            v-if="state.account_id"
            type="button"
            class="rounded-md border border-border px-3 py-2 disabled:opacity-60"
            :disabled="busy"
            @click="disconnect"
          >
            Disconnect
          </button>
        </div>
      </div>
    </template>
  </section>
</template>
