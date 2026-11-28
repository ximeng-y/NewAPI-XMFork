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
import type { StatusBadgeProps } from '@/components/status-badge'

import type { LowCacheArchiveState, LowCacheClassification } from '../types'

// 未识别上游缓存统计时既不显示为命中，也不显示为未命中
export function lowCacheClassificationLabelKey(
  classification?: LowCacheClassification | null
): string {
  if (classification === 'zero_hit') return 'No cache hit'
  if (classification === 'low_hit') return 'Low cache hit rate'
  return 'Cache statistics unknown'
}

export function lowCacheClassificationVariant(
  classification?: LowCacheClassification | null
): StatusBadgeProps['variant'] {
  if (classification === 'zero_hit') return 'red'
  if (classification === 'low_hit') return 'orange'
  return 'grey'
}

export function lowCacheArchiveStateLabelKey(
  state?: LowCacheArchiveState | null
): string {
  switch (state) {
    case 'saved':
      return 'Saved'
    case 'pending':
      return 'Pending write'
    case 'expired':
      return 'Expired'
    case 'evicted':
      return 'Reclaimed for capacity'
    case 'write_failed':
      return 'Write failed'
    default:
      return 'Not saved'
  }
}

export function lowCacheArchiveStateDescriptionKey(
  state?: LowCacheArchiveState | null,
  reason?: string
): string {
  if (state === 'expired') {
    return 'This request body sample has expired and can no longer be read'
  }
  if (state === 'evicted') {
    return 'This request body sample was reclaimed to free storage capacity'
  }
  if (state === 'pending') {
    return 'The request body sample is still being written'
  }
  if (state === 'write_failed') {
    return 'The request body sample could not be written and is unavailable'
  }
  switch (reason) {
    case 'input_below_min':
      return 'Not saved: the complete input is below the minimum'
    case 'rate_not_low':
      return 'Not saved: the cache hit rate is not below the threshold'
    case 'usage_unknown':
      return 'Not saved: the upstream cache statistics are unreliable'
    case 'disabled':
      return 'Not saved: automatic sampling is turned off'
    case 'consume_log_disabled':
      return 'Not saved: consume logs are turned off'
    case 'capacity_full':
      return 'Not saved: the storage capacity limit has been reached'
    case 'queue_full':
      return 'Not saved: the write queue was full'
    case 'reader_failed':
      return 'Not saved: the request body could not be read'
    default:
      return 'No request body is stored for this request'
  }
}
