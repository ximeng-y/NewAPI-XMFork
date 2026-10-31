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
import type {
  LowCacheArchiveItemView,
  LowCacheBodySource,
  LowCacheHistoryState,
  LowCacheSourceState,
} from '../types'

/** 历史项的顺序编号；current 返回 null。 */
export function lowCacheHistoryPosition(itemId: string): number | null {
  const match = /^previous-([1-9][0-9]{0,2})$/.exec(itemId)
  if (!match) return null
  return Number(match[1])
}

export function lowCacheSourceViewOf(
  item: LowCacheArchiveItemView,
  source: LowCacheBodySource
) {
  return source === 'upstream' ? item.upstream : item.client
}

export function lowCacheSourceSaved(
  item: LowCacheArchiveItemView | undefined,
  source: LowCacheBodySource
): boolean {
  if (!item) return false
  return lowCacheSourceViewOf(item, source).state === 'saved'
}

export function lowCacheSourceStateLabelKey(
  state?: LowCacheSourceState
): string {
  switch (state) {
    case 'saved':
      return 'Saved'
    case 'pending':
      return 'Pending write'
    case 'not_captured':
      return 'Not captured'
    case 'write_failed':
      return 'Write failed'
    case 'capacity_full':
      return 'Storage limit reached'
    case 'queue_full':
      return 'Write queue was full'
    default:
      return 'Not recorded'
  }
}

export function lowCacheSourceStateDescriptionKey(
  state?: LowCacheSourceState,
  reason?: string
): string {
  switch (state) {
    case 'pending':
      return 'This body is still being written and can be read shortly'
    case 'not_captured':
      return 'This body was not captured for this request'
    case 'write_failed':
      return 'This body could not be written and is unavailable'
    case 'capacity_full':
      return 'This body was not kept because the temporary buffer was full'
    case 'queue_full':
      return 'This body was not kept because the write queue was full'
    case 'not_recorded':
      return reason === 'not_recorded'
        ? 'This sample was written by an older version and has no such body'
        : 'No such body is recorded for this request'
    default:
      return 'This body is available'
  }
}

export function lowCacheItemStatusLabelKey(status?: string): string {
  switch (status) {
    case 'in_progress':
      return 'In progress'
    case 'failed':
      return 'Failed'
    default:
      return 'Completed'
  }
}

export function lowCacheHistoryStateLabelKey(
  state?: LowCacheHistoryState
): string {
  switch (state) {
    case 'ready':
      return 'Complete'
    case 'partial':
      return 'Partial'
    case 'disabled':
      return 'History is turned off'
    case 'unavailable':
      return 'History is not available'
    default:
      return 'No earlier requests recorded'
  }
}

export function lowCacheHistoryReasonDescriptionKey(reason?: string): string {
  switch (reason) {
    case 'candidate_shortage':
      return 'Fewer earlier requests of this channel and model were available than configured'
    case 'identity_unknown':
      return 'The final model was not identified, so earlier requests were not recorded'
    case 'capture_unavailable':
      return 'The temporary recent-request buffer was unavailable when this request was sent'
    case 'source_unavailable':
      return 'Some earlier requests were found but their bodies were not fully saved'
    default:
      return 'Earlier requests of the same channel and final model are shown here'
  }
}

/**
 * 默认比较基准：最近（编号最小）的、已完成且所选来源可读的历史项。
 * 不把高命中历史自动视为同会话，仅按渠道与最终模型保存顺序选取。
 */
export function pickDefaultBaseline(
  items: LowCacheArchiveItemView[],
  source: LowCacheBodySource
): LowCacheArchiveItemView | null {
  const candidates = items
    .filter((item) => lowCacheHistoryPosition(item.item_id) !== null)
    .filter(
      (item) => item.status === 'completed' && lowCacheSourceSaved(item, source)
    )
    .sort(
      (left, right) =>
        (lowCacheHistoryPosition(left.item_id) ?? 0) -
        (lowCacheHistoryPosition(right.item_id) ?? 0)
    )
  return candidates[0] ?? null
}

export function lowCacheItemsOf(
  items: LowCacheArchiveItemView[] | undefined
): LowCacheArchiveItemView[] {
  return items ?? []
}
