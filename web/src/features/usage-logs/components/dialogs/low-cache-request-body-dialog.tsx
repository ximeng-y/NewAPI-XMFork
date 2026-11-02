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
import { ChevronDown, Loader2, RefreshCw } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  CodeBlock,
  CodeBlockCopyButton,
} from '@/components/ai-elements/code-block'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { cn } from '@/lib/utils'

import {
  lowCacheBodyKey,
  useLowCacheBodies,
} from '../../hooks/use-low-cache-bodies'
import { lowCacheArchiveStateDescriptionKey } from '../../lib/low-cache'
import {
  lowCacheHistoryPosition,
  lowCacheItemsOf,
  lowCacheSourceStateDescriptionKey,
  lowCacheSourceStateLabelKey,
  lowCacheSourceViewOf,
  pickDefaultBaseline,
} from '../../lib/low-cache-history'
import type {
  LowCacheArchiveItemView,
  LowCacheBodySource,
  LowCacheLogInfo,
  LowCacheRequestBodyData,
} from '../../types'
import { LowCacheDiagnosisHeader } from './low-cache-diagnosis-header'
import { LowCacheDiffView } from './low-cache-diff-view'
import { LowCacheRequestList } from './low-cache-request-list'
import { LowCacheRequestPreview } from './low-cache-request-preview'

interface LowCacheRequestBodyDialogProps {
  requestId: string
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Diagnosis carried by the log row, used until the API answers. */
  diagnosis?: LowCacheLogInfo
}

type DialogTab = 'preview' | 'diff' | 'raw'

function bodyOf(entry: {
  state: string
  data: LowCacheRequestBodyData | null
}) {
  if (entry.state !== 'ready') return null
  if (entry.data?.body_state !== 'saved') return null
  return typeof entry.data.body === 'string' ? entry.data.body : null
}

/**
 * 低缓存命中的请求诊断弹窗：左侧固定本次请求与同渠道同最终模型的近期请求，
 * 右侧按所选项与正文来源只读查看预览、差异或原始 JSON。正文按需加载，
 * 关闭后清空，不持久化任何内容。
 */
export function LowCacheRequestBodyDialog(
  props: LowCacheRequestBodyDialogProps
) {
  const { t } = useTranslation()
  const [selectedItemId, setSelectedItemId] = useState('current')
  const [source, setSource] = useState<LowCacheBodySource>('upstream')
  const [tab, setTab] = useState<DialogTab>('preview')
  const [historyOpen, setHistoryOpen] = useState(true)

  // 包级元数据来自 hook 的独立维护，不随某个来源的正文缓存回退到 pending
  const { entries, meta, load, ensureLoad } = useLowCacheBodies(
    props.requestId,
    props.open
  )
  const data = meta
  const items = useMemo(() => lowCacheItemsOf(data?.items), [data])
  const current = items.find((item) => item.item_id === 'current')
  const history = items.filter(
    (item) => lowCacheHistoryPosition(item.item_id) !== null
  )
  const selectedEntry = entries[lowCacheBodyKey(selectedItemId, source)]

  const state = data?.state ?? props.diagnosis?.archive.state ?? 'pending'
  const classification =
    data?.classification ?? props.diagnosis?.classification ?? 'unknown'
  const hitRate =
    data?.hit_rate_percent ?? props.diagnosis?.hit_rate_percent ?? null
  const inputTotal =
    data?.input_tokens_total ?? props.diagnosis?.input_tokens_total ?? null
  const cacheRead =
    data?.cache_read_tokens ?? props.diagnosis?.cache_read_tokens ?? null

  // 所选的每一项都固定为差异比较的左侧基准；选中本次请求时用最近的默认可读基准
  const activeBaselineId =
    selectedItemId !== 'current'
      ? selectedItemId
      : (pickDefaultBaseline(items, source)?.item_id ?? null)

  const selectedBody = selectedEntry ? bodyOf(selectedEntry) : null
  const currentEntry = entries[lowCacheBodyKey('current', source)]
  const currentBody = currentEntry ? bodyOf(currentEntry) : null
  const baselineItem = items.find((item) => item.item_id === activeBaselineId)
  const baselineEntry = activeBaselineId
    ? entries[lowCacheBodyKey(activeBaselineId, source)]
    : undefined
  const baselineBody = baselineEntry ? bodyOf(baselineEntry) : null

  // 首次打开：读取本次请求的两个来源，用于展示来源可用性与历史列表
  useEffect(() => {
    if (!props.open) return
    ensureLoad('current', 'upstream')
    ensureLoad('current', 'client')
  }, [ensureLoad, props.open])

  // 选中项或来源变化后按需读取；所选项已有记录时不重复请求
  useEffect(() => {
    if (!props.open) return
    ensureLoad(selectedItemId, source)
  }, [ensureLoad, props.open, selectedItemId, source])

  // 差异视图需要本次请求与默认基准的同一来源正文
  useEffect(() => {
    if (!props.open || tab !== 'diff') return
    ensureLoad('current', source)
    if (activeBaselineId) ensureLoad(activeBaselineId, source)
  }, [activeBaselineId, ensureLoad, props.open, source, tab])

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      // 关闭后回到初始状态；正文由 useLowCacheBodies 清空
      setSelectedItemId('current')
      setTab('preview')
      setSource('upstream')
    }
    props.onOpenChange(next)
  }

  const changeSource = (next: LowCacheBodySource) => {
    setSource(next)
  }

  const retry = () => {
    load(selectedItemId, source)
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={handleOpenChange}
      title={t('Cache diagnosis')}
      description={t(
        'Request bodies are stored as they were sent and may contain sensitive content'
      )}
      contentClassName='sm:max-w-5xl'
      contentHeight='min(80vh, 900px)'
      bodyClassName='space-y-4'
    >
      <LowCacheDiagnosisHeader
        current={current}
        classification={classification}
        archiveState={state}
        hitRate={hitRate}
        inputTotal={inputTotal}
        cacheRead={cacheRead}
        thresholdPercent={props.diagnosis?.threshold_percent ?? null}
        createdAt={data?.created_at}
        expiresAt={data?.expires_at}
      />

      <div className='flex min-w-0 flex-col gap-4 md:flex-row'>
        <aside className='flex min-w-0 shrink-0 flex-col gap-2 md:w-64'>
          <Button
            type='button'
            size='sm'
            variant='ghost'
            className='w-fit md:hidden'
            aria-expanded={historyOpen}
            onClick={() => setHistoryOpen((value) => !value)}
          >
            <ChevronDown
              className={cn(
                'size-3.5 transition-transform',
                historyOpen && 'rotate-180'
              )}
              aria-hidden='true'
            />
            {t('Requests in this sample')}
          </Button>
          <div className={cn('md:block', !historyOpen && 'hidden')}>
            <LowCacheRequestList
              current={current}
              history={history}
              data={data}
              selectedItemId={selectedItemId}
              baselineItemId={activeBaselineId}
              source={source}
              onSelect={setSelectedItemId}
            />
          </div>
        </aside>

        <section className='flex min-w-0 flex-1 flex-col gap-3'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <ToggleGroup
              value={[source]}
              onValueChange={(values) => {
                const next = values[0]
                if (next === 'client' || next === 'upstream') changeSource(next)
              }}
              variant='outline'
              size='sm'
              aria-label={t('Request body source')}
            >
              <ToggleGroupItem value='upstream'>
                {t('Final upstream request')}
              </ToggleGroupItem>
              <ToggleGroupItem value='client'>
                {t('Client original request')}
              </ToggleGroupItem>
            </ToggleGroup>
            <span className='text-muted-foreground text-[11px]'>
              {t('Viewing: {{item}} · {{source}}', {
                item:
                  selectedItemId === 'current'
                    ? t('this request')
                    : t('previous request {{position}}', {
                        position: selectedItemId.replace('previous-', ''),
                      }),
                source:
                  source === 'upstream'
                    ? t('final upstream request')
                    : t('client original request'),
              })}
            </span>
          </div>

          <SourceAvailability item={current} data={data} source={source} />

          <StatusMessage
            state={state}
            reason={data?.reason}
            selectedEntry={selectedEntry}
            onRetry={retry}
          />

          {state === 'saved' &&
          selectedEntry?.state === 'ready' &&
          !selectedBody ? (
            <p className='text-muted-foreground text-xs'>
              {t(
                lowCacheSourceStateDescriptionKey(
                  selectedEntry.data?.body_state,
                  selectedEntry.data?.body_reason
                )
              )}
            </p>
          ) : null}

          {selectedBody ? (
            <Tabs
              value={tab}
              onValueChange={(value) =>
                setTab(value === 'diff' || value === 'raw' ? value : 'preview')
              }
            >
              <TabsList>
                <TabsTrigger value='preview'>
                  {t('Request preview')}
                </TabsTrigger>
                <TabsTrigger value='diff'>{t('Difference')}</TabsTrigger>
                <TabsTrigger value='raw'>{t('Raw JSON')}</TabsTrigger>
              </TabsList>
              <TabsContent value='preview' className='min-w-0'>
                <LowCacheRequestPreview body={selectedBody} />
              </TabsContent>
              <TabsContent value='diff' className='min-w-0'>
                <DiffSection
                  baselineId={activeBaselineId}
                  baselineItem={baselineItem}
                  baselineBody={baselineBody}
                  currentBody={currentBody}
                  source={source}
                  baselineLoading={baselineEntry?.state === 'loading'}
                />
              </TabsContent>
              <TabsContent value='raw' className='min-w-0'>
                <CodeBlock
                  code={selectedBody}
                  language='json'
                  showToolbar
                  title={t('Raw JSON')}
                >
                  <CodeBlockCopyButton />
                </CodeBlock>
              </TabsContent>
            </Tabs>
          ) : null}
        </section>
      </div>
    </Dialog>
  )
}

function SourceAvailability(props: {
  item: LowCacheArchiveItemView | undefined
  data: LowCacheRequestBodyData | null
  source: LowCacheBodySource
}) {
  const { t } = useTranslation()
  if (!props.data?.items || !props.item) return null
  const clientView = lowCacheSourceViewOf(props.item, 'client')
  const upstreamView = lowCacheSourceViewOf(props.item, 'upstream')
  return (
    <div className='text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px]'>
      <span>
        {t('Client body')}: {t(lowCacheSourceStateLabelKey(clientView.state))}
      </span>
      <span>
        {t('Final upstream body')}:{' '}
        {t(lowCacheSourceStateLabelKey(upstreamView.state))}
      </span>
    </div>
  )
}

function StatusMessage(props: {
  state: LowCacheRequestBodyData['state']
  reason?: string
  selectedEntry?: { state: string; error: string }
  onRetry: () => void
}) {
  const { t } = useTranslation()
  if (props.selectedEntry?.state === 'loading') {
    return (
      <p className='text-muted-foreground flex items-center gap-2 text-xs'>
        <Loader2 className='size-3.5 animate-spin' />
        {t('Loading request body')}
      </p>
    )
  }
  if (props.selectedEntry?.state === 'error') {
    return (
      <div className='flex flex-wrap items-center gap-2'>
        <p className='text-muted-foreground text-xs'>
          {props.selectedEntry.error}
        </p>
        <Button size='sm' variant='outline' onClick={props.onRetry}>
          <RefreshCw className='size-3.5' />
          {t('Retry')}
        </Button>
      </div>
    )
  }
  if (props.state === 'pending') {
    return (
      <div className='flex flex-wrap items-center gap-2'>
        <p className='text-muted-foreground text-xs'>
          {t('The request body sample is still being written')}
        </p>
        <Button size='sm' variant='outline' onClick={props.onRetry}>
          <RefreshCw className='size-3.5' />
          {t('Retry')}
        </Button>
      </div>
    )
  }
  if (props.state === 'saved') return null
  return (
    <p className='text-muted-foreground text-xs'>
      {t(lowCacheArchiveStateDescriptionKey(props.state, props.reason))}
    </p>
  )
}

function DiffSection(props: {
  baselineId: string | null
  baselineItem: LowCacheArchiveItemView | undefined
  baselineBody: string | null
  currentBody: string | null
  source: LowCacheBodySource
  baselineLoading: boolean
}) {
  const { t } = useTranslation()
  if (!props.currentBody) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t('The current request body is not readable for this source')}
      </p>
    )
  }
  if (!props.baselineId || !props.baselineItem) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t(
          'No earlier request with a readable body is available for comparison. You can still read this request alone.'
        )}
      </p>
    )
  }
  if (props.baselineLoading && !props.baselineBody) {
    return (
      <p className='text-muted-foreground flex items-center gap-2 text-xs'>
        <Loader2 className='size-3.5 animate-spin' />
        {t('Loading earlier request body')}
      </p>
    )
  }
  if (!props.baselineBody) {
    return (
      <p className='text-muted-foreground text-xs'>
        {t('The earlier request body is not readable for this source')}
      </p>
    )
  }
  return (
    <LowCacheDiffView
      baselineBody={props.baselineBody}
      currentBody={props.currentBody}
      baselineItem={props.baselineItem}
      source={props.source}
    />
  )
}
