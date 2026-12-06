<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import AdminLayout from '@/admin/AdminLayout.vue'
import { adminApi, adminMessage, isStepUpRequired, type AdminApi, type MailSettings } from '@/admin/api'
import Notice from '@/components/Notice.vue'

const props = defineProps<{ api?: AdminApi }>()
const api = props.api ?? adminApi
const { t } = useI18n()
const router = useRouter()

const mail = ref<MailSettings | null>(null)
const loading = ref(true)
const error = ref('')
const notice = ref('')
const saving = ref(false)
const form = reactive({ host: '', port: '587', username: '', password: '', from_address: '', from_name: '', tls: false })

onMounted(load)

async function load(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    mail.value = await api.mail()
    form.host = mail.value.host
    form.port = String(mail.value.port || 587)
    form.username = mail.value.username
    form.password = ''
    form.from_address = mail.value.from_address
    form.from_name = mail.value.from_name
    form.tls = mail.value.tls
  } catch (err) {
    if (isStepUpRequired(err)) {
      await router.replace({ name: 'admin-confirm-password', query: { from: '/admin/mail' } })
      return
    }
    error.value = adminMessage(err)
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  saving.value = true
  error.value = ''
  notice.value = ''
  try {
    mail.value = await api.saveMail({
      host: form.host,
      port: Number(form.port),
      username: form.username,
      password: form.password,
      from_address: form.from_address,
      from_name: form.from_name,
      tls: form.tls,
    })
    form.password = ''
    notice.value = t('adminMailSaved')
  } catch (err) {
    error.value = adminMessage(err)
  } finally {
    saving.value = false
  }
}

async function test(): Promise<void> {
  error.value = ''
  notice.value = ''
  try {
    const result = await api.testMail()
    notice.value = t('adminTestSent', { email: result.to })
  } catch (err) {
    error.value = adminMessage(err)
  }
}

async function forget(): Promise<void> {
  error.value = ''
  notice.value = ''
  try {
    mail.value = await api.forgetMail()
    form.host = ''
    form.password = ''
    form.username = ''
    notice.value = t('adminMailForgotten')
  } catch (err) {
    error.value = adminMessage(err)
  }
}
</script>

<template>
  <AdminLayout>
    <h2 class="text-base font-semibold">{{ t('adminMail') }}</h2>
    <p class="mt-2 text-sm text-muted-foreground">{{ t('adminMailIntro') }}</p>
    <Notice v-if="error" class="mt-4" kind="error" :message="error" />
    <Notice v-if="notice" class="mt-4" kind="status" :message="notice" />
    <p v-if="loading" class="mt-4 text-sm text-muted-foreground" role="status">{{ t('loading') }}</p>

    <template v-if="mail">
      <div class="mt-4 rounded-lg border border-border p-4 text-sm" data-testid="mail-status">
        <span v-if="mail.status === 'saved'">{{ t('adminMailStatusSaved', { host: mail.host }) }}</span>
        <span v-else-if="mail.status === 'disabled'">{{ t('adminMailStatusDisabled', { host: mail.host }) }}</span>
        <span v-else>{{ t('adminMailStatusUnconfigured') }}</span>
        <p class="mt-1 text-xs text-muted-foreground">{{ t('adminMailSecretHint') }}</p>
      </div>

      <form class="mt-6 max-w-xl space-y-4" data-testid="mail-form" @submit.prevent="save">
        <div class="grid gap-4 sm:grid-cols-[1fr_8rem]">
          <label class="block text-sm">{{ t('adminMailHost') }}
            <input v-model="form.host" class="ui-field mt-1 block" data-testid="mail-host" required />
          </label>
          <label class="block text-sm">{{ t('adminMailPort') }}
            <input v-model="form.port" type="number" min="1" max="65535" class="ui-field mt-1 block" data-testid="mail-port" required />
          </label>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <label class="block text-sm">{{ t('adminMailUsername') }}
            <input v-model="form.username" autocomplete="off" class="ui-field mt-1 block" data-testid="mail-username" />
          </label>
          <label class="block text-sm">{{ t('adminMailPassword') }}
            <input v-model="form.password" type="password" autocomplete="new-password" :placeholder="mail.has_password ? t('adminMailKeepPassword') : ''"
              class="ui-field mt-1 block" data-testid="mail-password" />
          </label>
        </div>
        <div class="grid gap-4 sm:grid-cols-2">
          <label class="block text-sm">{{ t('adminMailFromAddress') }}
            <input v-model="form.from_address" type="email" class="ui-field mt-1 block" data-testid="mail-from-address" required />
          </label>
          <label class="block text-sm">{{ t('adminMailFromName') }}
            <input v-model="form.from_name" class="ui-field mt-1 block" data-testid="mail-from-name" required />
          </label>
        </div>
        <label class="flex items-center gap-2 text-sm">
          <input v-model="form.tls" type="checkbox" class="size-4" /> {{ t('adminMailTLS') }}
        </label>
        <div class="flex flex-wrap gap-2">
          <button type="submit" class="ui-button ui-button-primary" :disabled="saving" data-testid="mail-save">{{ t('save') }}</button>
          <button type="button" class="ui-button ui-button-outline" data-testid="mail-test" @click="test">{{ t('adminSendTest') }}</button>
          <button v-if="mail.status !== 'unconfigured'" type="button" class="ui-button ui-button-outline" data-testid="mail-forget" @click="forget">{{ t('adminMailForget') }}</button>
        </div>
      </form>
    </template>
  </AdminLayout>
</template>
