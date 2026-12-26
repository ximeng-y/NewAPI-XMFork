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
import { useTranslation } from 'react-i18next'

import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatNumber,
  formatPercent,
  formatTimestampToDate,
} from '@/lib/format'

import {
  lowCacheArchiveStateLabelKey,
  lowCacheClassificationLabelKey,
  lowCacheClassificationVariant,
} from '../../lib/low-cache'
import type {
  LowCacheArchiveItemView,
  LowCacheArchiveState,
  LowCacheClassification,
  LowCacheLogInfo,
} from '../../types'

const stateVariants: Record<LowCacheArchiveState, StatusBadgeProps['variant']> =
  {
    saved: 'green',
    pending: 'blue',
    not_saved: 'grey',
    expired: 'orange',
    evicted: 'orange',
    write_failed: 'red',
  }

interface LowCacheDiagnosisHeaderProps {
  current: LowCacheArchiveItemView | undefined
  classification: LowCacheClassification
  archiveState: LowCacheArchiveState
  hitRate: number | null
  inputTotal: number | null
  cacheRead: number | null
  thresholdPercent: number | null
  createdAt?: number
  expiresAt?: number
  diagnosis?: LowCacheLogInfo
}

/** 诊断概要：只显示服务端已判定的分类与原生缓存指标，未知不显示为未命中。 */
export function LowCacheDiagnosisHeader(props: LowCacheDiagnosisHeaderProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const item = props.current

  return (
    <div className='flex min-w-0 flex-col gap-2'>
      <div className='flex flex-wrap items-center gap-2'>
        <StatusBadge
          label={t(lowCacheClassificationLabelKey(props.classification))}
          variant={lowCacheClassificationVariant(props.classification)}
          size='sm'
        />
        <StatusBadge
          label={t(lowCacheArchiveStateLabelKey(props.archiveState))}
          variant={stateVariants[props.archiveState]}
          size='sm'
        />
        {item?.channel_id ? (
          <span className='text-muted-foreground font-mono text-[11px]'>
            {t('Channel {{id}}', { id: item.channel_id })}
          </span>
        ) : null}
      </div>

      {item ? (
        <p className='text-muted-foreground min-w-0 truncate font-mono text-[11px]'>
          {t('Client model')}: {item.client_model || '-'} · {t('Final model')}:{' '}
          {item.actual_model || item.route_model || '-'}
          {item.format ? ` · ${item.format}` : ''}
        </p>
      ) : null}

      <dl className='grid grid-cols-2 gap-x-4 gap-y-2 text-xs sm:grid-cols-4'>
        <div>
          <dt className='text-muted-foreground'>{t('Cache hit rate')}</dt>
          <dd className='font-mono tabular-nums'>
            {props.hitRate == null ? '-' : formatPercent(props.hitRate)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Complete input')}</dt>
          <dd className='font-mono tabular-nums'>
            {formatNumber(props.inputTotal, locale)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Cache read tokens')}</dt>
          <dd className='font-mono tabular-nums'>
            {formatNumber(props.cacheRead, locale)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Low hit threshold')}</dt>
          <dd className='font-mono tabular-nums'>
            {props.thresholdPercent == null
              ? '-'
              : formatPercent(props.thresholdPercent)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Saved at')}</dt>
          <dd className='font-mono tabular-nums'>
            {formatTimestampToDate(props.createdAt)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Expires at')}</dt>
          <dd className='font-mono tabular-nums'>
            {formatTimestampToDate(props.expiresAt)}
          </dd>
        </div>
      </dl>
    </div>
  )
}
