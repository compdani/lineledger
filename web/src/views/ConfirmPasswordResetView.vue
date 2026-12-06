<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { clientFor } from '@/auth/clients'
import { ensureFragmentCaptured, takeCapturedAuthFragment } from '@/auth/fragment'
import { confirmStaffPasswordReset } from '@/auth/lifecycle'
import { passwordMeetsPolicy } from '@/auth/constants'
import type { AuthFailure } from '@/auth/types'
import AuthLayout from '@/components/AuthLayout.vue'
import Notice from '@/components/Notice.vue'
import { failureMessageKey } from '@/i18n/failure'

ensureFragmentCaptured(window.location, window.history)
const token = takeCapturedAuthFragment()
const hasToken = token.length > 0

const { t } = useI18n()
const password = ref('')
const passwordConfirm = ref('')
const pending = ref(false)
const done = ref(false)
const localMessage = ref('')
const failure = ref<AuthFailure | null>(null)

async function onSubmit(): Promise<void> {
  failure.value = null
  localMessage.value = ''
  if (!passwordMeetsPolicy(password.value)) {
    localMessage.value = t('passwordPolicy')
    return
  }
  if (password.value !== passwordConfirm.value) {
    localMessage.value = t('passwordMismatch')
    return
  }
  pending.value = true
  const result = await confirmStaffPasswordReset(clientFor('staff'), token, password.value, passwordConfirm.value)
  pending.value = false
  if (!result.ok) {
    failure.value = result.failure
    if (result.failure.code === 'validation') {
      localMessage.value = t('passwordPolicy')
    }
    return
  }
  password.value = ''
  passwordConfirm.value = ''
  done.value = true
}
</script>

<template>
  <AuthLayout>
    <div class="flex flex-col gap-4">
      <h1 class="text-center text-xl font-semibold">{{ t('resetConfirmTitle') }}</h1>
      <Notice v-if="!hasToken" kind="error" :message="t('missingToken')" />
      <Notice v-if="done" kind="status" :message="t('resetDone')" />
      <form v-else-if="hasToken" class="flex flex-col gap-4" @submit.prevent="onSubmit">
        <Notice kind="error" :message="localMessage" />
        <Notice v-if="failure && !localMessage" kind="error" :message="t(failureMessageKey(failure.code))" />
        <label class="grid gap-1 text-sm font-medium" for="reset-password">
          <span>{{ t('newPassword') }}</span>
          <input id="reset-password" v-model="password" class="ui-field" type="password" autocomplete="new-password" required />
          <span class="text-xs font-normal text-muted-foreground">{{ t('passwordPolicy') }}</span>
        </label>
        <label class="grid gap-1 text-sm font-medium" for="reset-password-confirm">
          <span>{{ t('confirmPassword') }}</span>
          <input id="reset-password-confirm" v-model="passwordConfirm" class="ui-field" type="password" autocomplete="new-password" required />
        </label>
        <button class="ui-button ui-button-primary w-full" type="submit" :disabled="pending">
          {{ pending ? t('working') : t('savePassword') }}
        </button>
      </form>
      <RouterLink class="text-sm text-primary underline-offset-2 hover:underline" to="/login">{{ t('goToSignIn') }}</RouterLink>
    </div>
  </AuthLayout>
</template>
