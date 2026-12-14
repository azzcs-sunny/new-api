/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, test, vi } from 'vitest'

import { getWalletTransactions } from '../../api'
import { WalletTransactionsCard } from '../wallet-transactions-card'

vi.mock('../../api', () => ({
  getWalletTransactions: vi.fn(),
  isApiSuccess: (response: { success: boolean }) => response.success,
}))

const firstItem = {
  id: 'transaction-1',
  source: 'online_topup' as const,
  amount: 5000000,
  money: 10,
  trade_no: 'ORDER-123',
  payment_method: 'wechat',
  status: 'success' as const,
  create_time: 1757894400,
}
const secondItem = {
  id: 'affiliate-2',
  source: 'affiliate_reward' as const,
  amount: 300000,
  status: 'success' as const,
  create_time: 1757894300,
}

function renderHistory() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <WalletTransactionsCard />
    </QueryClientProvider>
  )
}

beforeEach(() => vi.mocked(getWalletTransactions).mockReset())

describe('wallet balance history', () => {
  test('does not show order number, payment method, or paid amount', async () => {
    vi.mocked(getWalletTransactions).mockResolvedValue({
      success: true,
      data: { items: [firstItem, secondItem], has_more: false },
    })
    const { container } = renderHistory()
    expect(await screen.findByText('Online top-up')).toBeInTheDocument()
    expect(screen.getByText('Referral reward')).toBeInTheDocument()
    expect(
      container.querySelector('.lucide-circle-dollar-sign')
    ).toBeInTheDocument()
    expect(screen.queryByText('Success')).not.toBeInTheDocument()
    expect(screen.queryByText(/ORDER-123/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Payment Method/)).not.toBeInTheDocument()
    expect(screen.queryByText(/^Payment:/)).not.toBeInTheDocument()
  })

  test('uses the returned cursor for next page and can return to the first page without a total', async () => {
    vi.mocked(getWalletTransactions).mockImplementation(
      async (_size, cursor) => ({
        success: true,
        data: cursor
          ? { items: [secondItem], has_more: false }
          : { items: [firstItem], has_more: true, next_cursor: 'next-page' },
      })
    )
    renderHistory()
    await screen.findByText('Online top-up')
    expect(screen.getByRole('button', { name: 'Previous' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    await screen.findByText('Referral reward')
    expect(getWalletTransactions).toHaveBeenLastCalledWith(10, 'next-page')
    expect(screen.getByText('Page 2')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Previous' }))
    await screen.findByText('Online top-up')
    await waitFor(() =>
      expect(getWalletTransactions).toHaveBeenLastCalledWith(10, '')
    )
    expect(screen.getByText('Page 1')).toBeInTheDocument()
  })

  test('retains navigation when the next page becomes empty after deletion', async () => {
    vi.mocked(getWalletTransactions)
      .mockResolvedValueOnce({
        success: true,
        data: {
          items: [firstItem],
          has_more: true,
          next_cursor: 'deleted-page',
        },
      })
      .mockResolvedValueOnce({
        success: true,
        data: { items: [], has_more: false },
      })
      .mockResolvedValue({
        success: true,
        data: { items: [firstItem], has_more: false },
      })
    renderHistory()
    await screen.findByText('Online top-up')
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    await screen.findByText('No balance changes yet')
    expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Previous' }))
    await screen.findByText('Online top-up')
  })
  test('disables pagination while loading and allows going back after a next-page failure', async () => {
    let rejectNext: (reason: Error) => void = () => undefined
    const firstPage = {
      success: true as const,
      data: { items: [firstItem], has_more: true, next_cursor: 'retry-page' },
    }
    vi.mocked(getWalletTransactions)
      .mockResolvedValueOnce(firstPage)
      .mockImplementationOnce(
        () =>
          new Promise((_resolve, reject) => {
            rejectNext = reject
          })
      )
      .mockResolvedValue(firstPage)
    renderHistory()
    await screen.findByText('Online top-up')
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Previous' })).toBeDisabled()
    )
    expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled()
    await act(async () => rejectNext(new Error('network unavailable')))
    await screen.findByText('Failed to load balance history')
    expect(screen.getByRole('button', { name: 'Retry' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Previous' }))
    await screen.findByText('Online top-up')
  })
})
