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

import { StatusBadge } from '@/components/status-badge'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatNumber,
  formatPercent,
  formatTimestampToDate,
} from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  lowCacheHistoryPosition,
  lowCacheHistoryReasonDescriptionKey,
  lowCacheHistoryStateLabelKey,
  lowCacheItemStatusLabelKey,
  lowCacheSourceSaved,
} from '../../lib/low-cache-history'
import type {
  LowCacheArchiveItemView,
  LowCacheBodySource,
  LowCacheHistoryState,
  LowCacheRequestBodyData,
} from '../../types'

interface LowCacheRequestListProps {
  current: LowCacheArchiveItemView | undefined
  history: LowCacheArchiveItemView[]
  data: LowCacheRequestBodyData | null
  selectedItemId: string
  baselineItemId: string | null
  source: LowCacheBodySource
  onSelect: (itemId: string) => void
}

/** 本次请求固定在顶部；历史从近到远，仅点选后才读取正文。 */
export function LowCacheRequestList(props: LowCacheRequestListProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const historyState = props.data?.history_state
  const requested = props.data?.history_requested

  return (
    <div className='flex min-w-0 flex-col gap-2'>
      <div className='flex items-center justify-between gap-2'>
        <h4 className='text-muted-foreground text-[11px] font-medium tracking-wide uppercase'>
          {t('Requests in this sample')}
        </h4>
        <span className='text-muted-foreground text-[11px] tabular-nums'>
          {t('Readable history {{available}} / {{requested}}', {
            available: formatNumber(props.data?.history_available ?? 0, locale),
            requested:
              requested == null ? '-' : formatNumber(requested, locale),
          })}
        </span>
      </div>

      {props.current ? (
        <RequestListButton
          title={t('This request')}
          subtitle={t('Low cache hit rate')}
          item={props.current}
          itemId='current'
          active={props.selectedItemId === 'current'}
          baseline={props.baselineItemId === 'current'}
          source={props.source}
          locale={locale}
          currentTokenId={props.current.token_id ?? null}
          onSelect={props.onSelect}
        />
      ) : null}

      {props.history.length > 0 ? (
        <ul className='flex min-w-0 flex-col gap-1'>
          {props.history.map((item) => (
            <li key={item.item_id}>
              <RequestListButton
                title={historyTitle(item, t)}
                subtitle={undefined}
                item={item}
                itemId={item.item_id}
                active={props.selectedItemId === item.item_id}
                baseline={props.baselineItemId === item.item_id}
                source={props.source}
                locale={locale}
                currentTokenId={props.current?.token_id ?? null}
                onSelect={props.onSelect}
              />
            </li>
          ))}
        </ul>
      ) : (
        <p className='text-muted-foreground text-xs'>
          {t('No earlier request of this channel and final model was kept')}
        </p>
      )}

      <dl className='text-muted-foreground flex flex-col gap-1 text-[11px]'>
        <div className='flex items-start gap-1'>
          <dt className='shrink-0'>{t('History')}:</dt>
          <dd className='min-w-0'>
            {t(
              lowCacheHistoryStateLabelKey(
                historyState as LowCacheHistoryState | undefined
              )
            )}
          </dd>
        </div>
        {props.data?.history_reason ? (
          <div className='flex items-start gap-1'>
            <dt className='shrink-0'>{t('Missing reason')}:</dt>
            <dd className='min-w-0'>
              {t(
                lowCacheHistoryReasonDescriptionKey(props.data.history_reason)
              )}
            </dd>
          </div>
        ) : null}
        {props.data?.archive_version === 1 ? (
          <p>
            {t(
              'This sample was written by an older version and has no earlier requests'
            )}
          </p>
        ) : null}
      </dl>
    </div>
  )
}

function historyTitle(
  item: LowCacheArchiveItemView,
  t: (key: string, params?: Record<string, string | number>) => string
): string {
  const position = lowCacheHistoryPosition(item.item_id)
  if (position == null) return item.item_id
  return t('Previous request {{position}}', { position })
}

function RequestListButton(props: {
  title: string
  subtitle?: string
  item: LowCacheArchiveItemView
  itemId: string
  active: boolean
  baseline: boolean
  source: LowCacheBodySource
  locale: Intl.LocalesArgument
  /** 本次请求所用的令牌；与历史项不同则提示，但不隐藏该历史项 */
  currentTokenId: number | null
  onSelect: (itemId: string) => void
}) {
  const { t } = useTranslation()
  const readable = lowCacheSourceSaved(props.item, props.source)
  const hitRate = props.item.hit_rate_percent
  const tokenId = props.item.token_id ?? null
  const differentToken =
    tokenId != null &&
    props.currentTokenId != null &&
    tokenId !== props.currentTokenId
  return (
    <button
      type='button'
      aria-pressed={props.active}
      onClick={() => props.onSelect(props.itemId)}
      className={cn(
        'hover:bg-muted/60 flex w-full min-w-0 flex-col gap-1 rounded-md border px-2 py-1.5 text-start transition-colors',
        props.active && 'border-primary/60 bg-muted/50',
        !props.active && 'border-transparent'
      )}
    >
      <span className='flex min-w-0 items-center justify-between gap-1'>
        <span className='flex min-w-0 items-center gap-1 text-xs font-medium'>
          <span className='truncate'>{props.title}</span>
          {props.baseline ? (
            <StatusBadge
              label={t('Comparison baseline')}
              variant='blue'
              size='sm'
              copyable={false}
            />
          ) : null}
        </span>
        <span className='text-muted-foreground shrink-0 font-mono text-[11px] tabular-nums'>
          {hitRate == null ? '-' : formatPercent(hitRate)}
        </span>
      </span>
      <span className='text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px]'>
        <span className='font-mono tabular-nums'>
          {formatTimestampToDate(props.item.sent_at)}
        </span>
        <span>{t(lowCacheItemStatusLabelKey(props.item.status))}</span>
        {tokenId != null ? (
          <span className='font-mono'>
            {t('Token {{id}}', { id: tokenId })}
          </span>
        ) : null}
        {differentToken ? (
          <span className='text-warning'>{t('Different token')}</span>
        ) : null}
        {!readable ? (
          <span className='text-warning'>
            {t('Body not readable for this source')}
          </span>
        ) : null}
      </span>
    </button>
  )
}
