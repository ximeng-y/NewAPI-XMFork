/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  flexRender,
  getCoreRowModel,
  getExpandedRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { fireEvent, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterAll, beforeEach, expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { UsageLog } from '../../data/schema'
import { foldErrorLogs, type FoldableLog } from '../../lib/log-folding'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { UsageLogsProvider } from '../usage-logs-provider'

vi.mock('@lobehub/icons', () => ({}))
vi.hoisted(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})
afterAll(() => vi.unstubAllGlobals())

function makeErrorLog(id: number, requestId: string): UsageLog {
  return {
    id,
    user_id: 1,
    created_at: 1_700_000_000 - id,
    type: 5,
    content: 'status_code=429, rps exhausted',
    username: 'user',
    token_name: 'token',
    model_name: 'gpt-4o',
    quota: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 23,
    channel_name: '',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify({ error_code: 'bad_response', status_code: 429 }),
    request_id: requestId,
    upstream_request_id: '',
  }
}

const i18n = createInstance()

function FoldedTable() {
  const rows = foldErrorLogs([
    makeErrorLog(3, 'req-a'),
    makeErrorLog(2, 'req-a'),
    makeErrorLog(1, 'req-a'),
  ])
  const table = useReactTable({
    data: rows,
    columns: useCommonLogsColumns(true, false),
    getCoreRowModel: getCoreRowModel(),
    getExpandedRowModel: getExpandedRowModel(),
    getRowId: (row: FoldableLog) => String(row.id),
    getSubRows: (row: FoldableLog) => row.children,
  })

  return (
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>
          <table>
            <tbody>
              {table.getRowModel().rows.map((row) => (
                <tr key={row.id} data-testid={`row-${row.original.id}`}>
                  {row.getVisibleCells().map((cell) => (
                    <td key={cell.id}>
                      {flexRender(
                        cell.column.columnDef.cell,
                        cell.getContext()
                      )}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </UsageLogsProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
}

beforeEach(async () => {
  await i18n.init({
    lng: 'en',
    resources: { en },
    interpolation: { escapeValue: false },
  })
  useSystemConfigStore.setState({
    config: {
      ...useSystemConfigStore.getState().config,
      currency: DEFAULT_CURRENCY_CONFIG,
    },
  })
})

test('hides the folded attempts until the newest row is expanded', () => {
  render(<FoldedTable />)

  expect(screen.getByTestId('row-3')).toBeInTheDocument()
  expect(screen.queryByTestId('row-2')).not.toBeInTheDocument()
  expect(screen.queryByTestId('row-1')).not.toBeInTheDocument()

  const toggle = screen.getByRole('button', { name: 'Show retry failures' })
  expect(toggle).toHaveAttribute('aria-expanded', 'false')

  fireEvent.click(toggle)

  expect(screen.getByTestId('row-2')).toBeInTheDocument()
  expect(screen.getByTestId('row-1')).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Show retry failures' })
  ).toHaveAttribute('aria-expanded', 'true')
})

test('shows the folded attempt count on the parent row', () => {
  render(<FoldedTable />)

  expect(screen.getByText('3 failed attempts')).toBeInTheDocument()
})
