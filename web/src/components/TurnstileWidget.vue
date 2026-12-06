<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { loadPublicConfig } from '@/auth/public-config'

/**
 * Cloudflare Turnstile widget. It is inert unless the server publishes a site
 * key, so self-hosted installs and the test suite never load the challenge
 * script. The parent owns the token; the server verifies it.
 */
const props = withDefaults(defineProps<{ action: string }>(), { action: '' })
const emit = defineEmits<{ 'update:token': [token: string] }>()

const container = ref<HTMLDivElement | null>(null)
const enabled = ref(false)
let widgetID: string | null = null

interface TurnstileAPI {
  render: (element: HTMLElement, options: Record<string, unknown>) => string
  remove: (id: string) => void
  reset: (id: string) => void
}

declare global {
  interface Window {
    turnstile?: TurnstileAPI
    __lineledgerTurnstileLoading?: Promise<void>
  }
}

function loadScript(): Promise<void> {
  if (window.turnstile) {
    return Promise.resolve()
  }
  if (window.__lineledgerTurnstileLoading) {
    return window.__lineledgerTurnstileLoading
  }
  window.__lineledgerTurnstileLoading = new Promise((resolve, reject) => {
    const existing = document.querySelector<HTMLScriptElement>('script[data-lineledger-turnstile]')
    if (existing) {
      existing.addEventListener('load', () => resolve())
      existing.addEventListener('error', () => reject(new Error('turnstile script failed')))
      return
    }
    const script = document.createElement('script')
    script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'
    script.async = true
    script.defer = true
    script.dataset.lineledgerTurnstile = 'true'
    script.addEventListener('load', () => resolve())
    script.addEventListener('error', () => reject(new Error('turnstile script failed')))
    document.head.appendChild(script)
  })
  return window.__lineledgerTurnstileLoading
}

onMounted(async () => {
  const config = await loadPublicConfig()
  if (!config.turnstile.enabled || !config.turnstile.site_key) {
    return
  }
  enabled.value = true
  try {
    await loadScript()
    if (!container.value || !window.turnstile) {
      return
    }
    widgetID = window.turnstile.render(container.value, {
      sitekey: config.turnstile.site_key,
      action: props.action || undefined,
      callback: (token: string) => emit('update:token', token),
      'expired-callback': () => emit('update:token', ''),
      'error-callback': () => emit('update:token', ''),
    })
  } catch {
    emit('update:token', '')
  }
})

function reset(): void {
  emit('update:token', '')
  if (widgetID && window.turnstile) {
    try {
      window.turnstile.reset(widgetID)
    } catch {
      // widget already gone
    }
  }
}

defineExpose({ reset })

onBeforeUnmount(() => {
  if (widgetID && window.turnstile) {
    try {
      window.turnstile.remove(widgetID)
    } catch {
      // widget already gone
    }
  }
})
</script>

<template>
  <div v-if="enabled" ref="container" data-testid="turnstile-widget" />
</template>
