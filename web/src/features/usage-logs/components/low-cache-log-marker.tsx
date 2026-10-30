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
import { FileJson } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { formatPercent } from '@/lib/format'

import {
  lowCacheClassificationLabelKey,
  lowCacheClassificationVariant,
} from '../lib/low-cache'
import type { LowCacheLogInfo } from '../types'
import { LowCacheRequestBodyDialog } from './dialogs/low-cache-request-body-dialog'

/**
 * LowCacheLogMarker shows the reliable cache diagnosis of one log row and the
 * shortcut that loads its archived request body on demand. Unknown statistics
 * are never shown as "no cache hit".
 */
export function LowCacheLogMarker(props: {
  diagnosis: LowCacheLogInfo
  requestId?: string
  /** compact drops the percentage so table cells stay narrow. */
  compact?: boolean
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const { diagnosis } = props

  if (
    diagnosis.classification !== 'zero_hit' &&
    diagnosis.classification !== 'low_hit'
  ) {
    return null
  }

  const label =
    props.compact || diagnosis.classification === 'zero_hit'
      ? t(lowCacheClassificationLabelKey(diagnosis.classification))
      : `${t('Low cache hit rate')} ${formatPercent(diagnosis.hit_rate_percent)}`
  const variant = lowCacheClassificationVariant(diagnosis.classification)
  const canOpen = !!props.requestId && diagnosis.archive.state !== 'not_saved'

  return (
    <div className='flex min-w-0 flex-wrap items-center gap-1'>
      <StatusBadge label={label} variant={variant} size='sm' copyable={false} />
      {canOpen ? (
        <Button
          size='sm'
          variant='ghost'
          className='text-muted-foreground hover:text-foreground h-5 gap-1 px-1 text-[11px]'
          onClick={() => setOpen(true)}
        >
          <FileJson className='size-3' aria-hidden='true' />
          {t('View request body')}
        </Button>
      ) : null}
      {canOpen ? (
        <LowCacheRequestBodyDialog
          requestId={props.requestId ?? ''}
          open={open}
          onOpenChange={setOpen}
          diagnosis={diagnosis}
        />
      ) : null}
    </div>
  )
}
