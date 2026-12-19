import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { History } from './History'

it('shows a failed first collection without treating it as zero differences', async () => {
  const fetch = vi.fn(async () =>
    Response.json({
      runs: [{ id: 1, time: '2026-12-19T01:00:00Z', status: 'FAILED' }],
      peers: [{ peer: 'F17', seconds: null, status: 'FAILED', objects: 0, error: 'timeout' }],
    }),
  )
  vi.stubGlobal('fetch', fetch)
  render(<History group="FAB" />)
  await screen.findByText('timeout')
  expect(screen.getByText('尚無完整結果')).toBeTruthy()
  fireEvent.click(screen.getByText('近 7 天'))
  await waitFor(() =>
    expect(fetch).toHaveBeenCalledWith('/api/v1/history?group=FAB&days=7', expect.anything()),
  )
  vi.unstubAllGlobals()
})
