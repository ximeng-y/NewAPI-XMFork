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
import { Loader2, RefreshCw } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  CodeBlock,
  CodeBlockCopyButton,
} from '@/components/ai-elements/code-block'
import { Dialog } from '@/components/dialog'
import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatNumber,
  formatPercent,
  formatTimestampToDate,
} from '@/lib/format'

import { getLowCacheRequestBody } from '../../api'
import {
  lowCacheArchiveStateDescriptionKey,
  lowCacheArchiveStateLabelKey,
  lowCacheClassificationLabelKey,
  lowCacheClassificationVariant,
} from '../../lib/low-cache'
import type {
  LowCacheArchiveState,
  LowCacheLogInfo,
  LowCacheRequestBodyData,
} from '../../types'

type LoadState = 'loading' | 'ready' | 'error'

interface LowCacheRequestBodyDialogProps {
  requestId: string
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Diagnosis carried by the log row, used until the API answers. */
  diagnosis?: LowCacheLogInfo
}

const stateVariants: Record<LowCacheArchiveState, StatusBadgeProps['variant']> =
  {
    saved: 'green',
    pending: 'blue',
    not_saved: 'grey',
    expired: 'orange',
    write_failed: 'red',
  }

export function LowCacheRequestBodyDialog({
  requestId,
  open,
  onOpenChange,
  diagnosis,
}: LowCacheRequestBodyDialogProps) {
  const { t, i18n } = useTranslation()
  const [data, setData] = useState<LowCacheRequestBodyData | null>(null)
  const [loadState, setLoadState] = useState<LoadState>('loading')
  const [error, setError] = useState('')
  const abortRef = useRef<AbortController | null>(null)
  const requestSeq = useRef(0)

  const load = useCallback(() => {
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    const seq = ++requestSeq.current
    setLoadState('loading')
    setError('')

    getLowCacheRequestBody(requestId, { signal: controller.signal })
      .then((payload) => {
        // 关闭或重新加载后到达的响应不能恢复正文
        if (seq !== requestSeq.current || controller.signal.aborted) return
        setData(payload)
        setLoadState('ready')
      })
      .catch((err: unknown) => {
        if (seq !== requestSeq.current || controller.signal.aborted) return
        setData(null)
        setLoadState('error')
        setError(err instanceof Error ? err.message : String(err))
      })
  }, [requestId])

  useEffect(() => {
    if (!open) {
      // 关闭时中止请求并清理正文与错误状态
      abortRef.current?.abort()
      abortRef.current = null
      requestSeq.current += 1
      setData(null)
      setLoadState('loading')
      setError('')
      return
    }
    load()
    return () => {
      abortRef.current?.abort()
      abortRef.current = null
    }
  }, [open, load])

  const locale = toIntlLocale(i18n.language)
  const info = data
  const archiveState: LowCacheArchiveState = info?.state ?? 'pending'
  const hitRate = info?.hit_rate_percent ?? diagnosis?.hit_rate_percent ?? null
  const inputTotal =
    info?.input_tokens_total ?? diagnosis?.input_tokens_total ?? null
  const cacheRead =
    info?.cache_read_tokens ?? diagnosis?.cache_read_tokens ?? null
  const thresholdPercent = diagnosis?.threshold_percent ?? null

  const classification =
    info?.classification ?? diagnosis?.classification ?? 'unknown'

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Request body sample')}
      description={t(
        'The client request body is stored as it was received and may contain sensitive content'
      )}
      contentClassName='sm:max-w-3xl'
      contentHeight='auto'
      bodyClassName='space-y-4'
    >
      <div className='flex flex-wrap items-center gap-2'>
        <StatusBadge
          label={t(lowCacheClassificationLabelKey(classification))}
          variant={lowCacheClassificationVariant(classification)}
          size='sm'
        />
        <StatusBadge
          label={t(lowCacheArchiveStateLabelKey(archiveState))}
          variant={stateVariants[archiveState]}
          size='sm'
        />
        {archiveState === 'pending' && (
          <Button
            size='sm'
            variant='outline'
            onClick={load}
            disabled={loadState === 'loading'}
          >
            {loadState === 'loading' ? (
              <Loader2 className='size-3.5 animate-spin' />
            ) : (
              <RefreshCw className='size-3.5' />
            )}
            {t('Retry')}
          </Button>
        )}
      </div>

      <dl className='grid grid-cols-2 gap-x-4 gap-y-2 text-xs sm:grid-cols-4'>
        <div>
          <dt className='text-muted-foreground'>{t('Cache hit rate')}</dt>
          <dd className='font-mono tabular-nums'>
            {hitRate == null ? '-' : formatPercent(hitRate)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Complete input')}</dt>
          <dd className='font-mono tabular-nums'>
            {formatNumber(inputTotal, locale)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Cache read tokens')}</dt>
          <dd className='font-mono tabular-nums'>
            {formatNumber(cacheRead, locale)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Low hit threshold')}</dt>
          <dd className='font-mono tabular-nums'>
            {thresholdPercent == null ? '-' : formatPercent(thresholdPercent)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Saved at')}</dt>
          <dd className='font-mono tabular-nums'>
            {formatTimestampToDate(info?.created_at)}
          </dd>
        </div>
        <div>
          <dt className='text-muted-foreground'>{t('Expires at')}</dt>
          <dd className='font-mono tabular-nums'>
            {formatTimestampToDate(info?.expires_at)}
          </dd>
        </div>
      </dl>

      {loadState === 'error' && (
        <p className='text-muted-foreground text-xs'>{error}</p>
      )}

      {loadState === 'ready' && awaitBody(info) && (
        <CodeBlock
          code={info?.body ?? ''}
          language='json'
          showToolbar
          title={t('Request body')}
        >
          <CodeBlockCopyButton />
        </CodeBlock>
      )}

      {loadState === 'ready' && !awaitBody(info) && (
        <p className='text-muted-foreground text-xs'>
          {t(lowCacheArchiveStateDescriptionKey(archiveState, info?.reason))}
        </p>
      )}
    </Dialog>
  )
}

function awaitBody(info: LowCacheRequestBodyData | null): boolean {
  return info?.state === 'saved' && typeof info.body === 'string'
}
