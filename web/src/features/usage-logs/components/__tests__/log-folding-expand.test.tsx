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
  getCoreRowModel,
  getExpandedRowModel,
  useReactTable,
  type ColumnDef,
  type Row,
} from '@tanstack/react-table'
import { fireEvent, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { useMemo, type ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterAll, beforeEach, expect, test, vi } from 'vitest'

import { DataTableRow } from '@/components/data-table'
import en from '@/i18n/locales/en.json'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { UsageLog } from '../../data/schema'
import {
  foldErrorLogs,
  foldRowId,
  type FoldableLog,
} from '../../lib/log-folding'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { UsageLogsMobileList } from '../usage-logs-mobile-card'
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

const chainLogs = [
  makeErrorLog(3, 'req-a'),
  makeErrorLog(2, 'req-a'),
  makeErrorLog(1, 'req-a'),
]
// Same display positions, different request: this is what a refresh or a
// filter change puts on screen when the page window moved.
const otherChainLogs = [
  makeErrorLog(3, 'req-b'),
  makeErrorLog(2, 'req-b'),
  makeErrorLog(1, 'req-b'),
]

const i18n = createInstance()

// Mirrors the real table: same row id and expand configuration as
// UsageLogsTable, columns from the shared factory, and the shared memoized
// row, so the render path matches production.
function useFoldedTable(logs: UsageLog[]) {
  const rows = useMemo(() => foldErrorLogs(logs), [logs])
  const columns = useCommonLogsColumns(true, false) as ColumnDef<
    FoldableLog,
    unknown
  >[]

  return useReactTable({
    data: rows,
    columns,
    getCoreRowModel: getCoreRowModel(),
    getExpandedRowModel: getExpandedRowModel(),
    getRowId: (row: FoldableLog) => foldRowId(row),
    getSubRows: (row: FoldableLog) => row.children,
  })
}

function FoldedDesktopTable(props: { logs: UsageLog[] }) {
  const table = useFoldedTable(props.logs)

  return (
    <table>
      <tbody>
        {table.getRowModel().rows.map((row: Row<FoldableLog>) => (
          <DataTableRow
            key={row.id}
            row={row}
            cellRenderColumns={table.options.columns}
          />
        ))}
      </tbody>
    </table>
  )
}

function FoldedMobileList(props: { logs: UsageLog[] }) {
  const table = useFoldedTable(props.logs)

  return <UsageLogsMobileList table={table} logCategory='common' />
}

function Providers(props: { children: ReactNode }) {
  return (
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <I18nextProvider i18n={i18n}>
        <UsageLogsProvider>{props.children}</UsageLogsProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
}

function getFoldToggle() {
  return screen.getByRole('button', { name: 'Show retry failures' })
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

test('hides the folded attempts until the shared table row is expanded', () => {
  render(
    <Providers>
      <FoldedDesktopTable logs={chainLogs} />
    </Providers>
  )

  expect(screen.getAllByRole('row')).toHaveLength(1)

  const toggle = getFoldToggle()
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  expect(toggle.querySelector('svg.lucide-chevron-right')).not.toBeNull()

  fireEvent.click(toggle)

  // The shared row is memoized on the row object, which does not change while
  // expanding; the toggle has to re-render from the explicit state snapshot.
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(toggle.querySelector('svg.lucide-chevron-down')).not.toBeNull()
  expect(screen.getAllByRole('row')).toHaveLength(3)

  fireEvent.click(toggle)

  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  expect(screen.getAllByRole('row')).toHaveLength(1)
})

test('shows the folded attempt count on the parent row', () => {
  render(
    <Providers>
      <FoldedDesktopTable logs={chainLogs} />
    </Providers>
  )

  expect(screen.getByText('3 failed attempts')).toBeInTheDocument()
})

test('collapses an expanded fold when another request takes the same display position', () => {
  const { rerender } = render(
    <Providers>
      <FoldedDesktopTable logs={chainLogs} />
    </Providers>
  )

  fireEvent.click(getFoldToggle())
  expect(screen.getAllByRole('row')).toHaveLength(3)

  // Display ids are renumbered per response, so the new request occupies the
  // same ids; the fold opened for the previous one must not carry over.
  rerender(
    <Providers>
      <FoldedDesktopTable logs={otherChainLogs} />
    </Providers>
  )

  expect(getFoldToggle()).toHaveAttribute('aria-expanded', 'false')
  expect(screen.getAllByRole('row')).toHaveLength(1)
})

test('collapses an expanded fold on the mobile list when the displayed group changes', () => {
  const { rerender } = render(
    <Providers>
      <FoldedMobileList logs={chainLogs} />
    </Providers>
  )

  const toggle = getFoldToggle()
  fireEvent.click(toggle)
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getAllByText('gpt-4o')).toHaveLength(3)

  rerender(
    <Providers>
      <FoldedMobileList logs={otherChainLogs} />
    </Providers>
  )

  expect(getFoldToggle()).toHaveAttribute('aria-expanded', 'false')
  expect(screen.getAllByText('gpt-4o')).toHaveLength(1)
})

test('keeps the fold expanded when a refresh returns the same records', () => {
  const { rerender } = render(
    <Providers>
      <FoldedDesktopTable logs={chainLogs} />
    </Providers>
  )

  fireEvent.click(getFoldToggle())

  rerender(
    <Providers>
      <FoldedDesktopTable logs={[...chainLogs]} />
    </Providers>
  )

  expect(getFoldToggle()).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getAllByRole('row')).toHaveLength(3)
})
