<script setup lang="ts">
import { ref } from 'vue'
import { ClientResponseError } from 'pocketbase'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { clientFor } from '@/auth/clients'
import { cachedMe, signOut, validateSession } from '@/auth/session'
import AuthLayout from '@/components/AuthLayout.vue'
import Notice from '@/components/Notice.vue'
import { safeInternalPath } from '@/format'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const documents = ref(cachedMe('staff')?.outstandingLegal ?? [])
const accepted = ref(false)
const saving = ref(false)
const message = ref('')

function destination(): string {
  const from = safeInternalPath(route.query.from)
  return from && router.resolve(from).name !== 'legal-accept' ? from : '/companies'
}

async function accept(): Promise<void> {
  if (!accepted.value || !documents.value.length || saving.value) return
  saving.value = true
  message.value = ''
  try {
    await clientFor('staff').send('/api/lineledger/legal/accept', {
      method: 'POST',
      body: {
        accepted: true,
        documents: documents.value.map(({ key, version }) => ({ key, version })),
      },
    })
    await router.replace(destination())
  } catch (error) {
    if (error instanceof ClientResponseError && (error.status === 401 || error.status === 403)) {
      await leave()
    } else if (error instanceof ClientResponseError && error.status === 409) {
      accepted.value = false
      try {
        documents.value = (await validateSession('staff')).outstandingLegal ?? []
        if (documents.value.length === 0) await router.replace(destination())
        else message.value = t('legalChanged')
      } catch {
        message.value = t('legalSaveFailed')
      }
    } else {
      message.value = t('legalSaveFailed')
    }
  } finally {
    saving.value = false
  }
}

async function leave(): Promise<void> {
  signOut('staff')
  await router.replace('/login')
}
</script>

<template>
  <AuthLayout>
    <form class="flex flex-col gap-4" @submit.prevent="accept">
      <div>
        <h1 class="text-center text-xl font-semibold">{{ t('legalTitle') }}</h1>
        <p class="mt-2 text-sm text-muted-foreground">{{ t('legalIntro') }}</p>
      </div>
      <Notice kind="error" :message="message" />
      <ul class="divide-y divide-border rounded-md border border-border">
        <li v-for="document in documents" :key="document.key" class="flex items-center justify-between gap-3 px-3 py-2">
          <span>{{ t(document.key === 'terms' ? 'legalTerms' : 'legalPrivacy') }}</span>
          <a :href="document.url" target="_blank" rel="noopener noreferrer" class="text-primary underline">
            {{ t('legalRead') }}
          </a>
        </li>
      </ul>
      <label class="flex items-start gap-3 text-sm">
        <input v-model="accepted" type="checkbox" :disabled="saving" required />
        {{ t('legalAgree') }}
      </label>
      <button type="submit" class="ui-button ui-button-primary" :disabled="saving || !accepted">
        {{ saving ? t('working') : t('legalContinue') }}
      </button>
      <button type="button" class="text-sm text-primary underline" :disabled="saving" @click="leave">
        {{ t('signOut') }}
      </button>
    </form>
  </AuthLayout>
</template>
