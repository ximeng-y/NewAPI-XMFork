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
import { useMemo, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import {
  parseNormalizedRequest,
  stringifyUnknown,
  type PreviewBlock,
  type PreviewTool,
  type NormalizedRequestPreview,
} from '../../lib/low-cache-preview'

const LONG_TEXT_LIMIT = 1200

const protocolLabelKeys: Record<NormalizedRequestPreview['protocol'], string> =
  {
    openai_chat: 'OpenAI Chat',
    openai_responses: 'OpenAI Responses',
    claude: 'Claude',
    gemini: 'Gemini',
    unknown: 'Unrecognized request format',
  }

interface LowCacheRequestPreviewProps {
  body: string
}

/** 只读结构化预览；未知内容保留原文，不请求任何远程资源。 */
export function LowCacheRequestPreview(props: LowCacheRequestPreviewProps) {
  const { t } = useTranslation()
  const preview = useMemo(
    () => parseNormalizedRequest(props.body),
    [props.body]
  )
  const hasSettings =
    Object.keys(preview.cacheSettings).length > 0 ||
    Object.keys(preview.otherSettings).length > 0

  return (
    <div className='flex min-w-0 flex-col gap-4'>
      <div className='text-muted-foreground flex flex-wrap items-center gap-2 text-xs'>
        <span>{t(protocolLabelKeys[preview.protocol])}</span>
        <span aria-hidden='true'>·</span>
        <span>
          {t('{{count}} message(s)', { count: preview.messages.length })}
        </span>
        <span aria-hidden='true'>·</span>
        <span>{t('{{count}} tool(s)', { count: preview.tools.length })}</span>
        {preview.cacheBreakpoints > 0 ? (
          <>
            <span aria-hidden='true'>·</span>
            <span>
              {t('{{count}} cache breakpoint(s)', {
                count: preview.cacheBreakpoints,
              })}
            </span>
          </>
        ) : null}
      </div>

      {preview.protocol === 'unknown' ? (
        <PreviewText text={props.body} />
      ) : null}

      {preview.instructions.length > 0 ? (
        <section className='flex min-w-0 flex-col gap-2'>
          <SectionTitle>{t('Instructions')}</SectionTitle>
          {preview.instructions.map((instruction, index) => (
            <div
              // eslint-disable-next-line react/no-array-index-key -- 只读请求正文没有块 ID，正文在同一弹窗内不变
              key={`instruction-${index}`}
              className='border-border/70 min-w-0 rounded-md border'
            >
              <div className='text-muted-foreground bg-muted/30 border-border/70 border-b px-2 py-1 text-[11px]'>
                {t('Instruction {{index}}', { index: index + 1 })}
              </div>
              <PreviewText text={instruction} />
            </div>
          ))}
        </section>
      ) : null}

      {preview.tools.length > 0 ? (
        <section className='flex min-w-0 flex-col gap-2'>
          <SectionTitle>{t('Tool definitions')}</SectionTitle>
          {preview.tools.map((tool) => (
            <PreviewToolItem key={tool.name} tool={tool} />
          ))}
        </section>
      ) : null}

      {preview.messages.length > 0 ? (
        <section className='flex min-w-0 flex-col gap-2'>
          <SectionTitle>{t('Messages')}</SectionTitle>
          <ol className='flex min-w-0 flex-col gap-2'>
            {preview.messages.map((message) => (
              <li
                key={`message-${message.index}`}
                className='border-border/70 min-w-0 rounded-md border'
              >
                <div className='text-muted-foreground bg-muted/30 border-border/70 flex items-center justify-between gap-2 border-b px-2 py-1 text-[11px]'>
                  <span className='font-mono'>
                    #{message.index + 1} {message.role}
                  </span>
                  <span>
                    {t('{{count}} block(s)', { count: message.blocks.length })}
                  </span>
                </div>
                <div className='flex min-w-0 flex-col gap-2 p-2'>
                  {message.blocks.map((block, blockIndex) => (
                    <MessageBlock
                      // eslint-disable-next-line react/no-array-index-key -- 只读请求正文没有块 ID，正文在同一弹窗内不变
                      key={`block-${blockIndex}`}
                      block={block}
                      index={blockIndex}
                    />
                  ))}
                </div>
              </li>
            ))}
          </ol>
        </section>
      ) : null}

      {hasSettings ? (
        <section className='flex min-w-0 flex-col gap-2'>
          <SectionTitle>{t('Cache-related settings')}</SectionTitle>
          <SettingList values={preview.cacheSettings} emptyLabel={t('None')} />
          <SectionTitle>{t('Other request settings')}</SectionTitle>
          <SettingList values={preview.otherSettings} emptyLabel={t('None')} />
        </section>
      ) : null}
    </div>
  )
}

function SectionTitle(props: { children: ReactNode }) {
  return (
    <h5 className='text-muted-foreground text-[11px] font-medium tracking-wide uppercase'>
      {props.children}
    </h5>
  )
}

function PreviewToolItem(props: { tool: PreviewTool }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <div className='border-border/70 min-w-0 rounded-md border'>
      <div className='text-muted-foreground bg-muted/30 border-border/70 flex items-center justify-between gap-2 border-b px-2 py-1 text-[11px]'>
        <span className='truncate font-mono'>{props.tool.name}</span>
        <Button
          type='button'
          size='sm'
          variant='ghost'
          className='h-6 px-1.5 text-[11px]'
          aria-expanded={open}
          onClick={() => setOpen((value) => !value)}
        >
          {open ? t('Hide definition') : t('Show definition')}
        </Button>
      </div>
      <div className='flex min-w-0 flex-col gap-2 p-2'>
        {props.tool.description ? (
          <PreviewText text={props.tool.description} />
        ) : null}
        {open ? (
          <pre className='bg-muted/30 max-h-72 overflow-auto rounded p-2 font-mono text-[11px] break-words whitespace-pre-wrap'>
            {stringifyUnknown(props.tool.raw)}
          </pre>
        ) : null}
      </div>
    </div>
  )
}

function blockLabelKey(kind: PreviewBlock['kind']): string {
  switch (kind) {
    case 'tool_call':
      return 'Tool call'
    case 'tool_result':
      return 'Tool result'
    case 'image':
      return 'Image'
    case 'unknown':
      return 'Unknown block'
    default:
      return 'Text'
  }
}

function MessageBlock(props: { block: PreviewBlock; index: number }) {
  const { t } = useTranslation()
  const labelKey = blockLabelKey(props.block.kind)
  if (props.block.kind === 'text') {
    return <PreviewText text={props.block.text} />
  }
  return (
    <div className='flex min-w-0 flex-col gap-1'>
      <span className='text-muted-foreground text-[11px]'>
        {t('{{kind}} {{index}}', { kind: t(labelKey), index: props.index + 1 })}
      </span>
      {props.block.kind === 'image' ? (
        <span className='text-muted-foreground font-mono text-[11px] break-all'>
          {props.block.text}
        </span>
      ) : (
        <PreviewText
          text={
            props.block.raw && props.block.kind === 'unknown'
              ? stringifyUnknown(props.block.raw)
              : props.block.text
          }
        />
      )}
    </div>
  )
}

function SettingList(props: {
  values: Record<string, unknown>
  emptyLabel: string
}) {
  const entries = Object.entries(props.values)
  if (entries.length === 0) {
    return <p className='text-muted-foreground text-xs'>{props.emptyLabel}</p>
  }
  return (
    <dl className='grid min-w-0 grid-cols-1 gap-1 text-xs sm:grid-cols-[minmax(0,10rem)_minmax(0,1fr)]'>
      {entries.map(([key, value]) => (
        <div key={key} className='contents'>
          <dt className='text-muted-foreground truncate font-mono'>{key}</dt>
          <dd className='min-w-0 font-mono break-all whitespace-pre-wrap'>
            {typeof value === 'string' ? value : stringifyUnknown(value)}
          </dd>
        </div>
      ))}
    </dl>
  )
}

/**
 * 长文本默认折叠，展开后保留原文空白与换行。折叠只是显示，不截断比较用的文本。
 */
function PreviewText(props: { text: string }) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  if (!props.text) {
    return <span className='text-muted-foreground text-xs'>{t('Empty')}</span>
  }
  const long = props.text.length > LONG_TEXT_LIMIT
  const shown =
    long && !expanded ? props.text.slice(0, LONG_TEXT_LIMIT) : props.text
  return (
    <div className='flex min-w-0 flex-col gap-1'>
      <pre className='max-w-full min-w-0 overflow-auto font-mono text-xs break-words whitespace-pre-wrap'>
        {shown}
        {long && !expanded ? '…' : ''}
      </pre>
      {long ? (
        <Button
          type='button'
          size='sm'
          variant='ghost'
          className='h-6 w-fit px-1.5 text-[11px]'
          aria-expanded={expanded}
          onClick={() => setExpanded((value) => !value)}
        >
          {expanded
            ? t('Show less')
            : t('Show full text ({{count}} characters)', {
                count: props.text.length,
              })}
        </Button>
      ) : null}
    </div>
  )
}
