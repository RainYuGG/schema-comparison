import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { Explorer } from './Explorer'

it('loads summaries only and jumps directly to a result beyond the first page', async () => {
  const owner = {
    kind: 'OWNER',
    id: 'a',
    name: 'APP',
    path: [],
    changed: 2,
    total: 2001,
    hasObject: true,
  }
  const table = {
    kind: 'TABLE',
    id: 'b',
    name: 'ORDERS',
    path: [owner],
    changed: 1,
    total: 1,
    hasObject: true,
  }
  const group = {
    name: 'test',
    run: 1,
    status: 'SUCCESS',
    peers: ['A', 'B'],
    ready: true,
    stale: false,
    time: '',
  }
  const urls: string[] = []
  const fetch = vi.fn(async (url: string) => {
    urls.push(url)
    const query = new URL(url, 'http://localhost').searchParams
    if (url.includes('/objects/')) return Response.json({ missing: [], versions: [], changed: [] })
    if (url.includes('/search') || query.get('focus')) return Response.json({ nodes: [table] })
    if (query.get('parent') === 'a')
      return Response.json({ nodes: [{ ...table, id: 'c', name: 'FIRST' }], next: 100 })
    return Response.json({ nodes: query.get('parent') ? [] : [owner] })
  })
  vi.stubGlobal('fetch', fetch)
  Element.prototype.scrollIntoView = vi.fn()
  render(<Explorer group={group} peers={group.peers} reload={() => {}} />)
  await screen.findByText('FIRST', { selector: '.item-label' })
  expect(urls.some((u) => u.includes('/objects/'))).toBe(false)
  fireEvent.change(screen.getByLabelText('搜尋物件'), { target: { value: 'orders' } })
  fireEvent.click(await screen.findByText('ORDERS'))
  await waitFor(() => expect(urls.some((u) => u.includes('/objects/b'))).toBe(true))
  expect(urls.some((u) => u.includes('focus=b'))).toBe(true)
  expect(urls.some((u) => u.includes('cursor=100'))).toBe(false)
  vi.unstubAllGlobals()
})
