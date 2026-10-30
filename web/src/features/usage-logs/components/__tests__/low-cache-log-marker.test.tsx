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
import { render, screen } from '@testing-library/react'
import { describe, expect, test } from 'vitest'

import { LowCacheLogMarker } from '../low-cache-log-marker'
import type { LowCacheArchiveState, LowCacheLogInfo } from '../../types'

function diagnosis(
  overrides: Partial<LowCacheLogInfo> = {},
  archiveState: LowCacheArchiveState = 'saved'
): LowCacheLogInfo {
  return {
    version: 1,
    source: 'openai_chat',
    cache_read_reported: true,
    input_tokens_total_known: true,
    input_tokens_total: 8192,
    cache_read_tokens: 0,
    hit_rate_percent: 0,
    classification: 'zero_hit',
    threshold_percent: 50,
    min_input_tokens: 4096,
    archive: {
      state: archiveState,
      original_body_bytes: 2048,
    },
    ...overrides,
  }
}

function renderMarker(value: LowCacheLogInfo, requestId = 'req-1') {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <LowCacheLogMarker diagnosis={value} requestId={requestId} />
    </QueryClientProvider>
  )
}

describe('low cache log marker', () => {
  test('a reliable zero hit shows the zero-hit badge and the body shortcut', () => {
    renderMarker(diagnosis())

    expect(screen.getByText('No cache hit')).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'View request body' })
    ).toBeVisible()
  })

  test('a low hit shows the hit rate in the non-compact variant', () => {
    renderMarker(
      diagnosis({
        classification: 'low_hit',
        cache_read_tokens: 1024,
        hit_rate_percent: 12.5,
      })
    )

    expect(screen.getByText(/Low cache hit rate/)).toBeVisible()
  })

  test('unknown and normal classifications never render a marker', () => {
    const unknown = renderMarker(diagnosis({ classification: 'unknown' }))
    expect(unknown.container).toBeEmptyDOMElement()
    unknown.unmount()

    const normal = renderMarker(diagnosis({ classification: 'normal' }))
    expect(normal.container).toBeEmptyDOMElement()
  })

  test('a sample that was not saved keeps the badge but hides the body shortcut', () => {
    renderMarker(diagnosis({}, 'not_saved'))

    expect(screen.getByText('No cache hit')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'View request body' })
    ).not.toBeInTheDocument()
  })
})
