<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import AuthLayout from '@/components/AuthLayout.vue'
import Notice from '@/components/Notice.vue'
import { confirmPassword, consentRequest, decideConsent, PasswordRequiredError, previewConsent, scopeLabel, type ConsentPreview } from '@/oauth/api'

const query = consentRequest(useRoute().hash)
const preview = ref<ConsentPreview | null>(null)
const error = ref('')
const pending = ref(true)
const needsPassword = ref(false)
const password = ref('')

onMounted(async () => {
  try {
    if (!query) throw new Error('This authorization request is invalid or has expired.')
    preview.value = await previewConsent(query)
  } catch (err) {
    error.value = err instanceof Error ? err.message : 'The authorization request could not be loaded.'
  } finally {
    pending.value = false
  }
})

async function decide(decision: 'allow' | 'deny'): Promise<void> {
  if (!query || !preview.value || pending.value) return
  error.value = ''
  pending.value = true
  try {
    if (decision === 'allow' && needsPassword.value) {
      const entered = password.value
      password.value = ''
      if (!entered) throw new Error('Enter your password to authorize this app.')
      await confirmPassword(entered)
    }
    window.location.assign(await decideConsent(query, preview.value, decision))
  } catch (err) {
    if (err instanceof PasswordRequiredError) needsPassword.value = true
    else error.value = err instanceof Error ? err.message : 'The authorization request could not be completed.'
    pending.value = false
  }
}

function callbackHost(value: string): string {
  try {
    return new URL(value).host
  } catch {
    return value
  }
}
</script>

<template>
  <AuthLayout>
    <h1 class="text-2xl font-semibold">Authorize an app</h1>
    <p v-if="pending && !preview" class="mt-4 text-sm text-muted-foreground" role="status">Loading authorization request…</p>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <div v-if="preview" class="mt-4 space-y-5">
      <p class="text-sm"><strong>{{ preview.client }}</strong> is requesting access to <strong>{{ preview.company }}</strong>.</p>
      <div class="rounded-md border border-border px-4 py-3 text-sm">
        <h2 class="font-medium">Requested access</h2>
        <ul class="mt-2 list-inside list-disc">
          <li v-for="scope in preview.scopes" :key="scope">{{ scopeLabel(scope) }}</li>
        </ul>
      </div>
      <p class="text-sm text-muted-foreground">You’ll return to <strong>{{ callbackHost(preview.redirect_uri) }}</strong> after choosing.</p>
      <form v-if="needsPassword" @submit.prevent="decide('allow')">
        <label class="grid gap-1 text-sm font-medium" for="consent-password">
          <span>Confirm your password to authorize this app</span>
          <input id="consent-password" v-model="password" class="ui-field" type="password" autocomplete="current-password" :disabled="pending" />
        </label>
      </form>
      <div class="flex justify-end gap-2">
        <button class="ui-button ui-button-outline" type="button" :disabled="pending" @click="decide('deny')">Deny</button>
        <button class="ui-button ui-button-primary" type="button" :disabled="pending" @click="decide('allow')">Authorize</button>
      </div>
    </div>
  </AuthLayout>
</template>
