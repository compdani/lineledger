import { clientFor } from '@/auth/clients'

/**
 * Staff document repository.
 *
 * Mirrors internal/web/documents.go:
 *   GET    /companies/{slug}/documents
 *   POST   /companies/{slug}/documents/folders
 *   GET    /companies/{slug}/documents/folders/{id}
 *   PUT    /companies/{slug}/documents/folders/{id}
 *   DELETE /companies/{slug}/documents/folders/{id}
 *   GET    /companies/{slug}/documents/attached
 *   PUT    /companies/{slug}/documents/attachments/{id}
 */

const API_PREFIX = '/api/lineledger/companies'

export interface FolderSummary {
  id: number
  name: string
  parent_id: number | null
  shared: boolean
  viewer_members?: string[]
  child_count: number
  file_count: number
  created: string
  updated: string
}

export interface FolderFile {
  id: string
  record_id: string
  document_type: string
  document_id: number
  /** Source record number/name (invoice no, bill no, asset name…), when known. */
  document_label?: string
  original_filename: string
  description: string
  mime_type: string
  size_bytes: number
  uploaded_by?: string
  uploaded_by_name?: string
  created: string
  is_image: boolean
  inline_viewable: boolean
}

export interface FolderView {
  folder: FolderSummary
  can_manage: boolean
  breadcrumb: Array<{ id: number; name: string; visible: boolean }>
  subfolders: FolderSummary[]
  files: FolderFile[]
  member_options: Array<{ id: string; name: string }>
}

export interface AttachmentPage {
  items: FolderFile[]
  total: number
  page: number
  per_page: number
}

export interface FolderWritePayload {
  name: string
  parent_id?: number | null
  viewer_members?: string[] | null
}

export interface FoldersApi {
  list(slug: string): Promise<FolderSummary[]>
  create(slug: string, payload: FolderWritePayload): Promise<FolderSummary>
  get(slug: string, id: number): Promise<FolderView>
  update(slug: string, id: number, payload: FolderWritePayload): Promise<FolderSummary>
  remove(slug: string, id: number): Promise<void>
  attachmentIndex(slug: string, query: string, page: number): Promise<AttachmentPage>
  updateDescription(slug: string, id: string, description: string): Promise<FolderFile>
  updateFile(slug: string, folderId: number, id: string, payload: { original_filename: string; description: string }): Promise<FolderFile>
}

export class DocumentsApiError extends Error {
  status: number
  field?: string

  constructor(status: number, message: string, field?: string) {
    super(message)
    this.name = 'DocumentsApiError'
    this.status = status
    this.field = field
  }
}

function companyBase(slug: string): string {
  return `${API_PREFIX}/${encodeURIComponent(slug)}`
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

function errorMessage(payload: unknown, status: number): { message: string; field?: string } {
  if (payload && typeof payload === 'object') {
    const candidate = payload as { message?: unknown; errors?: Record<string, unknown> }
    if (candidate.errors && typeof candidate.errors === 'object') {
      for (const [field, value] of Object.entries(candidate.errors)) {
        if (Array.isArray(value) && typeof value[0] === 'string') {
          return { message: value[0], field }
        }
      }
    }
    if (typeof candidate.message === 'string' && candidate.message) {
      return { message: candidate.message }
    }
  }
  if (status === 403) return { message: 'You do not have access to this document.' }
  if (status === 404) return { message: 'The document was not found.' }
  if (status === 422) return { message: 'Check the highlighted fields.' }
  return { message: 'The document request failed.' }
}

async function jsonRequest(method: string, url: string, body?: unknown): Promise<unknown> {
  const token = staffToken()
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (token) headers.Authorization = `Bearer ${token}`
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const response = await fetch(url, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const payload = await readPayload(response)
  if (!response.ok) {
    const detail = errorMessage(payload, response.status)
    throw new DocumentsApiError(response.status, detail.message, detail.field)
  }
  return payload
}

export const foldersApi: FoldersApi = {
  async list(slug) {
    const payload = (await jsonRequest('GET', `${companyBase(slug)}/documents`)) as { items?: FolderSummary[] } | null
    return payload?.items ?? []
  },
  async create(slug, payload) {
    return (await jsonRequest('POST', `${companyBase(slug)}/documents/folders`, payload)) as FolderSummary
  },
  async get(slug, id) {
    return (await jsonRequest('GET', `${companyBase(slug)}/documents/folders/${id}`)) as FolderView
  },
  async update(slug, id, payload) {
    return (await jsonRequest('PUT', `${companyBase(slug)}/documents/folders/${id}`, payload)) as FolderSummary
  },
  async remove(slug, id) {
    await jsonRequest('DELETE', `${companyBase(slug)}/documents/folders/${id}`)
  },
  async attachmentIndex(slug, query, page) {
    const params = new URLSearchParams({ page: String(page), per_page: '25' })
    if (query.trim() !== '') params.set('q', query.trim())
    return (await jsonRequest('GET', `${companyBase(slug)}/documents/attached?${params.toString()}`)) as AttachmentPage
  },
  async updateDescription(slug, id, description) {
    return (await jsonRequest('PUT', `${companyBase(slug)}/documents/attachments/${encodeURIComponent(id)}`, {
      description,
    })) as FolderFile
  },
  async updateFile(slug, folderId, id, payload) {
    return (await jsonRequest(
      'PUT',
      `${companyBase(slug)}/documents/folders/${folderId}/files/${encodeURIComponent(id)}`,
      payload,
    )) as FolderFile
  },
}
