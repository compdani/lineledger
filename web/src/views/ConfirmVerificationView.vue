<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { clientFor } from '@/auth/clients'
import { ensureFragmentCaptured, takeCapturedAuthFragment } from '@/auth/fragment'
import { confirmStaffVerification } from '@/auth/lifecycle'
import type { AuthFailure } from '@/auth/types'
import AuthLayout from '@/components/AuthLayout.vue'
import Notice from '@/components/Notice.vue'
import { failureMessageKey } from '@/i18n/failure'

const { t } = useI18n()
ensureFragmentCaptured(window.location, window.history)
const token = takeCapturedAuthFragment()
const status = ref<'working' | 'missing' | 'done' | 'error'>(token ? 'working' : 'missing')
const failure = ref<AuthFailure | null>(null)

if (token) {
  void confirmStaffVerification(clientFor('staff'), token).then((result) => {
    if (!result.ok) {
      failure.value = result.failure
      status.value = 'error'
      return
    }
    status.value = 'done'
  })
}
</script>

<template>
  <AuthLayout>
    <div class="flex flex-col gap-4">
      <h1 class="text-center text-xl font-semibold">{{ t('verifyTitle') }}</h1>
      <p v-if="status === 'working'" role="status">{{ t('verifyWorking') }}</p>
      <Notice v-else-if="status === 'missing'" kind="error" :message="t('missingToken')" />
      <Notice v-else-if="status === 'error' && failure" kind="error" :message="t(failureMessageKey(failure.code))" />
      <Notice v-else kind="status" :message="t('verifyDone')" />
      <RouterLink class="text-sm text-primary underline-offset-2 hover:underline" to="/login">{{ t('goToSignIn') }}</RouterLink>
    </div>
  </AuthLayout>
</template>
