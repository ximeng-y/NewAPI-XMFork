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
import { describe, expect, test } from 'vitest'

import type { UsageLog } from '../../data/schema'
import { foldErrorLogs } from '../log-folding'

function log(
  id: number,
  overrides: Partial<UsageLog> & { other?: string } = {}
): UsageLog {
  return {
    id,
    user_id: 1,
    created_at: 1_700_000_000 - id,
    type: 5,
    content: '',
    username: 'alice',
    token_name: 'default',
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
    other: '',
    request_id: '',
    upstream_request_id: '',
    ...overrides,
  }
}

function errorOther(code: string, statusCode = 429): string {
  return JSON.stringify({ error_code: code, status_code: statusCode })
}

describe('foldErrorLogs', () => {
  test('folds every failed attempt of one request under its newest row', () => {
    const rows = foldErrorLogs([
      log(3, { request_id: 'req-a', other: errorOther('bad_response') }),
      log(2, { request_id: 'req-a', other: errorOther('bad_response') }),
      log(1, { request_id: 'req-a', other: errorOther('bad_response') }),
    ])

    expect(rows).toHaveLength(1)
    expect(rows[0].id).toBe(3)
    expect(rows[0].fold).toEqual({ kind: 'chain', count: 3 })
    expect(rows[0].children?.map((child) => child.id)).toEqual([2, 1])
  })

  test('keeps a single error row of a request that did not retry', () => {
    const rows = foldErrorLogs([log(1, { request_id: 'req-a' })])

    expect(rows).toHaveLength(1)
    expect(rows[0].fold).toBeUndefined()
  })

  test('folds consecutive rows with the same channel, model and error code', () => {
    const rows = foldErrorLogs([
      log(3, { request_id: 'req-c', other: errorOther('rps_exhausted') }),
      log(2, { request_id: 'req-b', other: errorOther('rps_exhausted') }),
      log(1, { request_id: 'req-a', other: errorOther('rps_exhausted') }),
    ])

    expect(rows).toHaveLength(1)
    expect(rows[0].id).toBe(3)
    expect(rows[0].fold).toEqual({ kind: 'repeat', count: 3 })
    expect(rows[0].children?.map((child) => child.id)).toEqual([2, 1])
  })

  test('breaks a repeat group on a different channel, model, code or error type', () => {
    const cases: Array<[string, string, Partial<UsageLog>]> = [
      ['channel', errorOther('same_code'), { channel: 21 }],
      ['model', errorOther('same_code'), { model_name: 'gpt-4o-mini' }],
      ['code', errorOther('other_code'), {}],
      [
        'error type',
        JSON.stringify({
          error_code: 'same_code',
          error_type: 'upstream_error',
        }),
        {},
      ],
    ]

    for (const [label, secondOther, overrides] of cases) {
      const rows = foldErrorLogs([
        log(2, { request_id: 'req-b', other: secondOther, ...overrides }),
        log(1, { request_id: 'req-a', other: errorOther('same_code') }),
      ])

      expect(rows, label).toHaveLength(2)
      expect(
        rows.some((row) => row.fold),
        label
      ).toBe(false)
    }
  })

  test('keeps chains ahead of consecutive repeats and never folds a row twice', () => {
    const rows = foldErrorLogs([
      log(5, { request_id: 'req-x', other: errorOther('rps_exhausted') }),
      log(4, { request_id: 'req-x', other: errorOther('rps_exhausted') }),
      log(3, { request_id: 'req-y', other: errorOther('rps_exhausted') }),
      log(2, { request_id: 'req-z', other: errorOther('rps_exhausted') }),
      log(1, { request_id: 'req-w', other: errorOther('rps_exhausted') }),
    ])

    // Rows 5/4 are one chain; the remaining three share a repeat group.
    expect(rows).toHaveLength(2)
    expect(rows[0]).toMatchObject({ id: 5, fold: { kind: 'chain', count: 2 } })
    expect(rows[0].children?.map((child) => child.id)).toEqual([4])
    expect(rows[1]).toMatchObject({
      id: 3,
      fold: { kind: 'repeat', count: 3 },
    })
    expect(rows[1].children?.map((child) => child.id)).toEqual([2, 1])
  })

  test('does not merge a chain into a repeat group around it', () => {
    const rows = foldErrorLogs([
      log(4, { other: errorOther('rps_exhausted') }),
      log(3, { request_id: 'req-x', other: errorOther('rps_exhausted') }),
      log(2, { request_id: 'req-x', other: errorOther('rps_exhausted') }),
      log(1, { other: errorOther('rps_exhausted') }),
    ])

    // The chain sits between two lone rows, so the outer rows never become
    // neighbours and each of them stays unfolded.
    expect(rows.map((row) => row.id)).toEqual([4, 3, 1])
    expect(rows[1].fold).toEqual({ kind: 'chain', count: 2 })
    expect(rows[0].fold).toBeUndefined()
    expect(rows[2].fold).toBeUndefined()
  })

  test('leaves non-error rows in place and out of every group', () => {
    const rows = foldErrorLogs([
      log(4, { type: 2, content: '', request_id: 'req-2' }),
      log(3, { request_id: 'req-a', other: errorOther('rps_exhausted') }),
      log(2, { request_id: 'req-b', other: errorOther('rps_exhausted') }),
      log(1, { request_id: 'req-c', other: errorOther('rps_exhausted') }),
    ])

    expect(rows.map((row) => row.id)).toEqual([4, 3])
    expect(rows[0].fold).toBeUndefined()
    expect(rows[1].fold).toEqual({ kind: 'repeat', count: 3 })
  })

  test('falls back to the stored message when a legacy row has no error code', () => {
    const sameMessage = foldErrorLogs([
      log(2, {
        request_id: 'req-b',
        content: 'status_code=429, rps exhausted',
      }),
      log(1, {
        request_id: 'req-a',
        content: 'status_code=429, rps exhausted',
      }),
    ])
    expect(sameMessage).toHaveLength(1)
    expect(sameMessage[0].fold).toEqual({ kind: 'repeat', count: 2 })

    const otherMessage = foldErrorLogs([
      log(2, {
        request_id: 'req-b',
        content: 'status_code=429, rps exhausted',
      }),
      log(1, {
        request_id: 'req-a',
        content: 'status_code=500, upstream failed',
      }),
    ])
    expect(otherMessage).toHaveLength(2)
  })

  test('copies rows so a fold never mutates the fetched page', () => {
    const rows = foldErrorLogs([
      log(2, { request_id: 'req-a', other: errorOther('rps_exhausted') }),
      log(1, { request_id: 'req-a', other: errorOther('rps_exhausted') }),
    ])

    expect(rows[0]).not.toHaveProperty('fold', undefined)
    expect(Object.keys(rows[0])).toContain('fold')
  })
})
