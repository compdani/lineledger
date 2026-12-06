export interface ListMeta {
  page: number
  total_pages: number
}

/** Reads every page of a paginated list, so no row is hidden past the first page. */
export async function listAll<T extends { items: unknown[]; meta?: ListMeta }>(
  request: <R>(path: string) => Promise<R>,
  path: string,
): Promise<T> {
  const first = await request<T>(path)
  const pages = first.meta?.total_pages ?? 1
  const items = [...first.items]
  for (let page = 2; page <= pages; page += 1) {
    const separator = path.includes('?') ? '&' : '?'
    const next = await request<T>(`${path}${separator}page=${page}`)
    items.push(...next.items)
  }
  return pages > 1 ? { ...first, items } : first
}
