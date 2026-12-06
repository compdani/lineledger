import { computed, ref, type Ref } from 'vue'
import { cachedMe } from '@/auth/session'
import type { InvoiceSettings } from '@/companies/invoiceSettings'
import type { DocumentLease } from '@/documents/api'
import type { EditLocksApi } from '@/editlock/api'
import { useServerEditLock } from '@/editlock/useEditLock'

export function useCompanyInvoiceSettingsWrite(company: Ref<string>, locks?: EditLocksApi) {
  const lock = useServerEditLock({ locks })
  const saving = ref(false)
  const membership = computed(() => cachedMe('staff')?.companies.find((member) => member.slug === company.value))
  const canWrite = computed(() => {
    const member = membership.value
    return Boolean(member && ['owner', 'admin'].includes(member.role) &&
      member.sections?.includes('settings') && !member.disabled_sections?.includes('settings'))
  })

  async function save(write: (lease?: DocumentLease) => Promise<InvoiceSettings>): Promise<InvoiceSettings> {
    const member = membership.value
    if (!member || !canWrite.value) throw new Error('You cannot update this company’s invoice settings.')
    if (saving.value) throw new Error('An invoice settings change is already being saved.')
    saving.value = true
    try {
      if (!(await lock.begin(company.value, 'companies', member.id))) throw new Error(lock.message.value)
      return await write(lock.credentials.value)
    } finally {
      await lock.release()
      saving.value = false
    }
  }
  return { canWrite, saving, save }
}
