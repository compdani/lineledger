import { expect, it, vi } from 'vitest'
import { listAll } from './listAll'

it('reads every page and keeps the filters', async () => {
  const request = vi.fn(async (path: string) => ({
    items: [path],
    meta: { page: 1, total_pages: 3 },
  })) as unknown as <R>(path: string) => Promise<R>
  const result = await listAll<{ items: string[] }>(request, '/bills?q=a')
  expect(result.items).toEqual(['/bills?q=a', '/bills?q=a&page=2', '/bills?q=a&page=3'])
})
