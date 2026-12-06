import { clientFor } from '@/auth/clients'

/**
 * Staff document attachments.
 *
 * Mirrors the routes registered in internal/web/attachments.go:
 *   GET    /companies/{slug}/attachments?document_type=&document_id=
 *   POST   /companies/{slug}/attachments?document_type=&document_id=
 *   GET    /companies/{slug}/attachments/{id}/download
 *   DELETE /companies/{slug}/attachments/{id}
 *
 * Uploads use XMLHttpRequest so the panel can show real byte progress.
 */

const API_PREFIX = '/api/lineledger/companies'

export type AttachmentDocumentType =
  | 'asset'
  | 'contact'
  | 'invoice'
  | 'credit_memo'
  | 'estimate'
  | 'sales_order'
  | 'sales_receipt'
  | 'customer_receipt'
  | 'bill'
  | 'bill_payment'
  | 'purchase_order'
  | 'vendor_credit'
  | 'expense'
  | 'cheque'
  | 'deposit'
  | 'journal_entry'
  | 'bank_reconciliation'
  | 'document_folder'
  | 'inbox_item'

export interface AttachmentItem {
  id: string
  record_id: string
  document_type: AttachmentDocumentType | string
  document_id: number
  original_filename: string
  description: string
  mime_type: string
  size_bytes: number
  uploaded_by?: string
  created: string
}

export interface UploadProgress {
  loaded: number
  total: number
}

export interface DownloadedAttachment {
  blob: Blob
  filename: string
}

export interface AttachmentsApi {
  list(slug: string, documentType: AttachmentDocumentType, documentId: number): Promise<AttachmentItem[]>
  upload(
    slug: string,
    documentType: AttachmentDocumentType,
    documentId: number,
    files: File[],
    onProgress: (progress: UploadProgress) => void,
  ): Promise<AttachmentItem[]>
  remove(slug: string, id: string): Promise<void>
  download(slug: string, id: string): Promise<DownloadedAttachment>
}

export class AttachmentsApiError extends Error {
  status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'AttachmentsApiError'
    this.status = status
  }
}

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
}

function documentQuery(documentType: AttachmentDocumentType, documentId: number): string {
  const query = new URLSearchParams({
    document_type: documentType,
    document_id: String(documentId),
  })
  return query.toString()
}

function staffToken(): string | null {
  try {
    return clientFor('staff').authStore.token || null
  } catch {
    return null
  }
}

async function readPayload(response: Response): Promise<unknown> {
  const type = response.headers.get('Content-Type') ?? ''
  if (!type.includes('application/json')) {
    return null
  }
  return response.json().catch(() => null)
}

function errorMessage(payload: unknown, status: number): string {
  if (payload && typeof payload === 'object') {
    const candidate = payload as { message?: unknown; errors?: Record<string, unknown> }
    if (candidate.errors && typeof candidate.errors === 'object') {
      for (const value of Object.values(candidate.errors)) {
        if (Array.isArray(value) && typeof value[0] === 'string') {
          return value[0]
        }
      }
    }
    if (typeof candidate.message === 'string' && candidate.message) {
      return candidate.message
    }
  }
  if (status === 413) {
    return 'The attachment is too large. Upload a file up to 10 MB.'
  }
  if (status === 403) {
    return 'You do not have access to this document.'
  }
  if (status === 404) {
    return 'The attachment was not found.'
  }
  return 'The attachment request failed.'
}

function filenameFromDisposition(value: string | null): string {
  if (!value) {
    return 'attachment'
  }
  const encoded = /filename\*=UTF-8''([^;]+)/i.exec(value)
  if (encoded?.[1]) {
    try {
      return decodeURIComponent(encoded[1])
    } catch {
      return encoded[1]
    }
  }
  const plain = /filename="?([^";]+)"?/i.exec(value)
  return plain?.[1] || 'attachment'
}

export const attachmentsApi: AttachmentsApi = {
  async list(slug, documentType, documentId) {
    const token = staffToken()
    const response = await fetch(
      `${companyBase(slug)}/attachments?${documentQuery(documentType, documentId)}`,
      { headers: token ? { Accept: 'application/json', Authorization: `Bearer ${token}` } : { Accept: 'application/json' } },
    )
    const payload = await readPayload(response)
    if (!response.ok) {
      throw new AttachmentsApiError(response.status, errorMessage(payload, response.status))
    }
    return ((payload as { items?: AttachmentItem[] } | null)?.items ?? [])
  },

  upload(slug, documentType, documentId, files, onProgress) {
    return new Promise<AttachmentItem[]>((resolve, reject) => {
      const xhr = new XMLHttpRequest()
      xhr.open('POST', `${companyBase(slug)}/attachments?${documentQuery(documentType, documentId)}`)
      xhr.setRequestHeader('Accept', 'application/json')
      const token = staffToken()
      if (token) {
        xhr.setRequestHeader('Authorization', `Bearer ${token}`)
      }
      xhr.upload.onprogress = (event) => {
        if (event.lengthComputable) {
          onProgress({ loaded: event.loaded, total: event.total })
        }
      }
      xhr.onload = () => {
        let payload: unknown = null
        try {
          payload = xhr.responseText ? JSON.parse(xhr.responseText) : null
        } catch {
          payload = null
        }
        if (xhr.status >= 200 && xhr.status < 300) {
          resolve((payload as { items?: AttachmentItem[] } | null)?.items ?? [])
          return
        }
        reject(new AttachmentsApiError(xhr.status, errorMessage(payload, xhr.status)))
      }
      xhr.onerror = () => reject(new AttachmentsApiError(0, 'The upload could not reach the server.'))
      const form = new FormData()
      for (const file of files) {
        form.append('files', file, file.name)
      }
      xhr.send(form)
    })
  },

  async remove(slug, id) {
    const token = staffToken()
    const response = await fetch(`${companyBase(slug)}/attachments/${encodeURIComponent(id)}`, {
      method: 'DELETE',
      headers: token ? { Accept: 'application/json', Authorization: `Bearer ${token}` } : { Accept: 'application/json' },
    })
    if (!response.ok) {
      const payload = await readPayload(response)
      throw new AttachmentsApiError(response.status, errorMessage(payload, response.status))
    }
  },

  async download(slug, id) {
    const token = staffToken()
    const response = await fetch(`${companyBase(slug)}/attachments/${encodeURIComponent(id)}/download`, {
      headers: token ? { Accept: 'application/octet-stream', Authorization: `Bearer ${token}` } : { Accept: 'application/octet-stream' },
    })
    if (!response.ok) {
      const payload = await readPayload(response)
      throw new AttachmentsApiError(response.status, errorMessage(payload, response.status))
    }
    return {
      blob: await response.blob(),
      filename: filenameFromDisposition(response.headers.get('Content-Disposition')),
    }
  },
}
