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
/**
 * Collapses repeated error rows of the current page into one parent row.
 *
 * Two rules, applied in this order:
 * 1. Retry chain: every attempt of one client request shares its request_id,
 *    and each failed attempt is written as its own error row. The rows of a
 *    chain collapse under the newest one.
 * 2. Consecutive repeats: neighbouring error rows with the same channel,
 *    model and error code collapse together when none of them belongs to a
 *    chain, so a row is folded at most once and chains win.
 *
 * Only the rows already fetched for the page are grouped; the server
 * paginates first, so a chain split across a page boundary shows up as two
 * shorter folds.
 */
import { LOG_TYPE_ENUM } from '../constants'
import type { UsageLog } from '../data/schema'
import type { LogOtherData } from '../types'
import { parseLogOther } from './format'

export type LogFoldKind = 'chain' | 'repeat'

export interface LogFoldInfo {
  kind: LogFoldKind
  /** Folded rows including the parent row itself. */
  count: number
}

/** A log row plus, when it heads a fold, the rows it hides. */
export type FoldableLog = UsageLog & {
  fold?: LogFoldInfo
  children?: FoldableLog[]
}

interface FoldGroup {
  kind: LogFoldKind
  /** Positions of the fold in the input, newest first. */
  members: number[]
}

/**
 * Folds the error rows of one page. Non-error rows keep their place and never
 * take part. Rows arrive newest first, so the first row of a group is its
 * newest and becomes the parent; the returned order follows the input order.
 */
export function foldErrorLogs(logs: UsageLog[]): FoldableLog[] {
  const repeatKeys = logs.map((log) =>
    isErrorRow(log) ? repeatKey(log) : null
  )
  const foldAt = new Map<number, FoldGroup>()
  const hidden = new Set<number>()

  // Chain pass. A lone error row of a request that did not retry stays as is.
  const chainByRequest = new Map<string, number[]>()
  logs.forEach((log, position) => {
    if (!isErrorRow(log) || !log.request_id) return
    const members = chainByRequest.get(log.request_id)
    if (members) members.push(position)
    else chainByRequest.set(log.request_id, [position])
  })
  const inChain = new Set<number>()
  for (const members of chainByRequest.values()) {
    if (members.length < 2) continue
    for (const position of members) inChain.add(position)
    foldAt.set(members[0], { kind: 'chain', members })
    for (const position of members.slice(1)) hidden.add(position)
  }

  // Consecutive pass. Grouping stops at any row that is not an unclaimed
  // error row with the same repeat key, so positions stay contiguous.
  let position = 0
  while (position < logs.length) {
    const key = repeatKeys[position]
    if (key === null || inChain.has(position) || hidden.has(position)) {
      position++
      continue
    }
    const members = [position]
    let next = position + 1
    while (
      next < logs.length &&
      repeatKeys[next] === key &&
      !inChain.has(next) &&
      !hidden.has(next)
    ) {
      members.push(next)
      next++
    }
    if (members.length >= 2) {
      foldAt.set(members[0], { kind: 'repeat', members })
      for (const member of members.slice(1)) hidden.add(member)
    }
    position = next
  }

  const folded: FoldableLog[] = []
  logs.forEach((log, index) => {
    if (hidden.has(index)) return
    const row: FoldableLog = { ...log }
    const group = foldAt.get(index)
    if (group) {
      row.fold = { kind: group.kind, count: group.members.length }
      row.children = group.members
        .slice(1)
        .map((member) => ({ ...logs[member] }))
    }
    folded.push(row)
  })

  return folded
}

/**
 * Row identity for the folded table. The `id` field is a display position
 * renumbered on every response, so keying a row by it alone hands the
 * expanded state of one fold to whatever request later occupies the same
 * position after a refresh or filter change. Adding the request id and submit
 * time keeps the identity of the actual record while still keeping the
 * siblings of one retry chain apart.
 */
export function foldRowId(log: FoldableLog): string {
  return `${log.id}:${log.request_id}:${log.created_at}`
}

/**
 * Identity of a repeating failure. The error code is missing on rows written
 * before it was recorded, so the masked message text (the stored content)
 * stands in for it there.
 */
function repeatKey(log: UsageLog): string {
  const other: LogOtherData | null = parseLogOther(log.other)
  return [
    String(log.channel),
    log.model_name,
    other?.error_code ?? '',
    other?.status_code ?? '',
    other?.error_type ?? '',
    other?.error_code || other?.status_code ? '' : log.content,
  ].join('\u0000')
}

function isErrorRow(log: UsageLog): boolean {
  return log.type === LOG_TYPE_ENUM.ERROR
}
