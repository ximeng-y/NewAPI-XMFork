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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

import {
  diffNormalizedRequests,
  type DiffSummary,
  type DiffTone,
} from '../../lib/low-cache-diff'
import { parseNormalizedRequest } from '../../lib/low-cache-preview'
import type { LowCacheArchiveItemView } from '../../types'

const toneVariants: Record<DiffTone, 'red' | 'grey' | 'orange'> = {
  change: 'red',
  neutral: 'grey',
  cause: 'orange',
}

const toneLabelKeys: Record<DiffTone, string> = {
  change: 'Observed change',
  neutral: 'Observed, without cache impact',
  cause: 'Possibly affects caching',
}

interface LowCacheDiffViewProps {
  baselineBody: string
  currentBody: string
  baselineItem: LowCacheArchiveItemView
  source: 'client' | 'upstream'
}

/**
 * 左侧为所选历史基准，右侧固定为本次请求。只显示观测到的变化与疑似影响，
 * 不宣称它是上游实际命中的缓存来源。
 */
export function LowCacheDiffView(props: LowCacheDiffViewProps) {
  const { t } = useTranslation()
  const result = useMemo(
    () =>
      diffNormalizedRequests(
        parseNormalizedRequest(props.baselineBody),
        parseNormalizedRequest(props.currentBody),
        props.baselineBody,
        props.currentBody
      ),
    [props.baselineBody, props.currentBody]
  )
  const changes = result.summaries.filter(
    (summary) => summary.tone === 'change' || summary.tone === 'cause'
  )

  return (
    <div className='flex min-w-0 flex-col gap-3'>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Comparing against {{baseline}} of the {{source}} body. The selected earlier request is not the cache source actually hit upstream.',
          {
            baseline:
              props.baselineItem.item_id === 'current'
                ? t('this request')
                : t('previous request {{position}}', {
                    position: props.baselineItem.item_id.replace(
                      'previous-',
                      ''
                    ),
                  }),
            source:
              props.source === 'upstream'
                ? t('final upstream request')
                : t('client original request'),
          }
        )}
      </p>

      {changes.length === 0 ? (
        <p className='text-muted-foreground text-xs'>
          {t('No observed change with a possible cache impact was found.')}
        </p>
      ) : null}

      <div className='flex flex-col gap-2'>
        {changes.map((summary) => (
          <DiffRow
            key={summaryId(summary)}
            summary={summary}
            source={props.source}
          />
        ))}
      </div>

      {result.summaries.length > changes.length ? (
        <details className='border-border/70 rounded-md border'>
          <summary className='text-muted-foreground cursor-pointer px-2 py-1.5 text-xs'>
            {t('Other observed differences')}
          </summary>
          <div className='flex flex-col gap-2 p-2'>
            {result.summaries
              .filter(
                (summary) =>
                  summary.tone !== 'change' && summary.tone !== 'cause'
              )
              .map((summary) => (
                <DiffRow
                  key={`neutral-${summaryId(summary)}`}
                  summary={summary}
                  source={props.source}
                />
              ))}
          </div>
        </details>
      ) : null}

      <p className='text-muted-foreground text-xs'>
        {t(
          'Only locally visible content is compared. Upstream-only content, cache expiry and routing or key changes are not visible here.'
        )}
      </p>
    </div>
  )
}

function summaryId(summary: DiffSummary): string {
  return `${summary.key}\u0000${summary.location ?? ''}\u0000${JSON.stringify(
    summary.params ?? {}
  )}`
}

function DiffRow(props: {
  summary: DiffSummary
  source: 'client' | 'upstream'
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <div className='border-border/70 min-w-0 rounded-md border px-2 py-1.5'>
      <div className='flex min-w-0 items-start justify-between gap-2'>
        <p
          className={cn(
            'min-w-0 text-xs break-words',
            props.summary.tone === 'cause' && 'text-warning'
          )}
        >
          {t(props.summary.key, props.summary.params)}
        </p>
        <StatusBadge
          label={t(toneLabelKeys[props.summary.tone])}
          variant={toneVariants[props.summary.tone]}
          size='sm'
          copyable={false}
        />
      </div>
      {props.summary.location ? (
        <p className='text-muted-foreground mt-1 font-mono text-[11px] break-all'>
          {props.summary.location}
        </p>
      ) : null}
      {props.summary.before !== undefined ||
      props.summary.after !== undefined ? (
        <Button
          type='button'
          size='sm'
          variant='ghost'
          className='mt-1 h-6 px-1.5 text-[11px]'
          aria-expanded={open}
          onClick={() => setOpen((value) => !value)}
        >
          {open ? t('Hide original content') : t('Show original content')}
        </Button>
      ) : null}
      {open ? (
        <div className='mt-1 grid min-w-0 grid-cols-1 gap-2 sm:grid-cols-2'>
          <div className='min-w-0'>
            <p className='text-muted-foreground text-[11px]'>
              {t('Earlier request')}
            </p>
            <pre className='bg-muted/30 max-h-60 overflow-auto rounded p-2 font-mono text-[11px] break-words whitespace-pre-wrap'>
              {props.summary.before ?? t('Empty')}
            </pre>
          </div>
          <div className='min-w-0'>
            <p className='text-muted-foreground text-[11px]'>
              {t('This request')}
            </p>
            <pre className='bg-muted/30 max-h-60 overflow-auto rounded p-2 font-mono text-[11px] break-words whitespace-pre-wrap'>
              {props.summary.after ?? t('Empty')}
            </pre>
          </div>
        </div>
      ) : null}
    </div>
  )
}
