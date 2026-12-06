<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { clientFor } from '@/auth/clients'
import { requestStaffPasswordReset } from '@/auth/lifecycle'
import type { AuthFailure } from '@/auth/types'
import AuthLayout from '@/components/AuthLayout.vue'
import Notice from '@/components/Notice.vue'
import TurnstileWidget from '@/components/TurnstileWidget.vue'
import { failureMessageKey } from '@/i18n/failure'

const { t } = useI18n()
const email = ref('')
const pending = ref(false)
const done = ref(false)
const failure = ref<AuthFailure | null>(null)
const turnstileToken = ref('')
const turnstile = ref<InstanceType<typeof TurnstileWidget> | null>(null)

async function onSubmit(): Promise<void> {
  failure.value = null
  done.value = false
  pending.value = true
  const result = await requestStaffPasswordReset(clientFor('staff'), email.value, turnstileToken.value)
  pending.value = false
  turnstile.value?.reset()
  if (!result.ok) {
    failure.value = result.failure
    return
  }
  done.value = true
}
</script>

<template>
  <AuthLayout>
    <form class="flex flex-col gap-6" @submit.prevent="onSubmit">
      <div class="text-center">
        <h1 class="text-xl font-semibold">Forgot password</h1>
        <p class="mt-2 text-sm text-muted-foreground">Enter your email to receive a password reset link</p>
      </div>
      <Notice v-if="failure" kind="error" :message="t(failureMessageKey(failure.code))" />
      <Notice v-if="done" kind="status" :message="t('resetSent')" />
      <div>
        <label class="text-sm font-medium" for="reset-email">Email address</label>
        <input id="reset-email" v-model="email" class="ui-field mt-2" type="email" autocomplete="username" placeholder="email@example.com" required autofocus />
      </div>
      <TurnstileWidget ref="turnstile" action="password-reset" @update:token="turnstileToken = $event" />
      <button class="ui-button ui-button-primary w-full" type="submit" :disabled="pending">
        {{ pending ? t('working') : 'Email password reset link' }}
      </button>
      <p class="text-center text-sm text-muted-foreground">
        Or, return to <RouterLink class="text-primary underline-offset-2 hover:underline" to="/login">log in</RouterLink>
      </p>
    </form>
  </AuthLayout>
</template>
