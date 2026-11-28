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

import {
  lowCacheArchiveStateDescriptionKey,
  lowCacheArchiveStateLabelKey,
} from '../low-cache'

describe('low cache archive state copy', () => {
  test('capacity reclamation is distinct from a failed write', () => {
    expect(lowCacheArchiveStateLabelKey('evicted')).toBe(
      'Reclaimed for capacity'
    )
    expect(lowCacheArchiveStateDescriptionKey('evicted')).toBe(
      'This request body sample was reclaimed to free storage capacity'
    )
    expect(lowCacheArchiveStateDescriptionKey('write_failed')).toBe(
      'The request body sample could not be written and is unavailable'
    )
  })

  test('legacy capacity-full logs keep their original readable reason', () => {
    expect(
      lowCacheArchiveStateDescriptionKey('not_saved', 'capacity_full')
    ).toBe('Not saved: the storage capacity limit has been reached')
  })
})
