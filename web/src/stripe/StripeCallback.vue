<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { stripeRequest } from './api'

const router = useRouter()
const error = ref('')
const cancelled = ref(false)

onMounted(async () => {
  const parameters = new URLSearchParams(location.hash.slice(1))
  history.replaceState(history.state, '', location.pathname)
  try {
    const result = await stripeRequest<{ company: string }>('staff', '/stripe/connect/callback', 'POST', {
      state: parameters.get('state') ?? '',
      code: parameters.get('code') ?? '',
      cancelled: parameters.has('error'),
    })
    if (result.company) {
      await router.replace({ name: 'settings-company', params: { company: result.company } })
    } else {
      cancelled.value = true
    }
  } catch (err) {
    error.value = err instanceof Error ? err.message : 'Couldn’t connect Stripe.'
  }
})
</script>

<template>
  <main class="mx-auto max-w-lg space-y-3 p-6">
    <h1 class="text-xl font-semibold">Connect Stripe</h1>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-else role="status">{{ cancelled ? 'Stripe connection was cancelled.' : 'Connecting Stripe…' }}</p>
    <RouterLink v-if="error || cancelled" :to="{ name: 'companies' }" class="inline-block text-primary underline">Back to companies</RouterLink>
  </main>
</template>
