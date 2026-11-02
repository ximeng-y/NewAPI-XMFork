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
/**
 * 两个同来源请求正文的只读差异摘要。它只描述本地可见的变化，不推断上游
 * 实际未命中的 token 或缓存是否失效；比较基于解析后的语义结构，并单独
 * 报告纯序列化差异。比较按消息、工具和顶层字段逐项进行，不做二次方规模的
 * 全量逐行 diff。
 */
import {
  stableStringify,
  type NormalizedRequestPreview,
  type PreviewBlock,
  type PreviewMessage,
  type PreviewTool,
} from './low-cache-preview'

export type DiffTone = 'change' | 'neutral' | 'cause'

export interface DiffSummary {
  /** i18n key，界面用 t() 渲染 */
  key: string
  params?: Record<string, string | number>
  tone: DiffTone
  /** 定位信息：消息/块下标、工具名或顶层字段名 */
  location?: string
  /** 局部原文，用于展开阅读 */
  before?: string
  after?: string
}

export interface RequestDiffResult {
  summaries: DiffSummary[]
  /** 只发现序列化差异（缩进、键顺序） */
  serializationOnly: boolean
  /** 完全没有可见差异 */
  noVisibleChange: boolean
  /** 可见内容共同前缀保留，只在尾部追加消息 */
  tailAppendedOnly: boolean
}

interface ToolChangeSet {
  added: string[]
  removed: string[]
  renamed: { before: string; after: string }[]
  descriptionChanged: { name: string; before: string; after: string }[]
  schemaChanged: { name: string; before: string; after: string }[]
  configChanged: { name: string; before: string; after: string }[]
  reordered: string[]
}

function toolsByName(tools: PreviewTool[]): Map<string, PreviewTool> {
  const map = new Map<string, PreviewTool>()
  for (const tool of tools) {
    map.set(tool.name, tool)
  }
  return map
}

/** 名称不同但 schema 与描述一致时视为改名；否则按删除 + 新增处理。 */
function matchRenames(
  removed: string[],
  added: string[],
  baseMap: Map<string, PreviewTool>,
  targetMap: Map<string, PreviewTool>
): { before: string; after: string }[] {
  const renamed: { before: string; after: string }[] = []
  for (const beforeName of removed) {
    const before = baseMap.get(beforeName)
    if (!before) continue
    const matchIndex = added.findIndex((afterName) => {
      const after = targetMap.get(afterName)
      if (!after) return false
      return (
        after.schemaText === before.schemaText &&
        after.description === before.description
      )
    })
    if (matchIndex < 0) continue
    const afterName = added.splice(matchIndex, 1)[0]
    removed.splice(removed.indexOf(beforeName), 1)
    renamed.push({ before: beforeName, after: afterName })
  }
  return renamed
}

function compareTools(
  base: PreviewTool[],
  target: PreviewTool[]
): ToolChangeSet {
  const changes: ToolChangeSet = {
    added: [],
    removed: [],
    renamed: [],
    descriptionChanged: [],
    schemaChanged: [],
    configChanged: [],
    reordered: [],
  }
  const baseMap = toolsByName(base)
  const targetMap = toolsByName(target)

  const removedCandidates = [...baseMap.keys()].filter(
    (name) => !targetMap.has(name)
  )
  const addedCandidates = [...targetMap.keys()].filter(
    (name) => !baseMap.has(name)
  )
  changes.renamed = matchRenames(
    removedCandidates,
    addedCandidates,
    baseMap,
    targetMap
  )
  changes.removed = removedCandidates
  changes.added = addedCandidates

  for (const [name, before] of baseMap) {
    const after = targetMap.get(name)
    if (!after) continue
    if (before.schemaText !== after.schemaText) {
      changes.schemaChanged.push({
        name,
        before: before.schemaText,
        after: after.schemaText,
      })
    } else if (before.description !== after.description) {
      changes.descriptionChanged.push({
        name,
        before: before.description,
        after: after.description,
      })
    } else if (stableStringify(before.raw) !== stableStringify(after.raw)) {
      changes.configChanged.push({
        name,
        before: JSON.stringify(before.raw, null, 2),
        after: JSON.stringify(after.raw, null, 2),
      })
    }
  }

  const baseOrder = base
    .map((tool) => tool.name)
    .filter((name) => targetMap.has(name))
  const targetOrder = target
    .map((tool) => tool.name)
    .filter((name) => baseMap.has(name))
  const sameOrder =
    baseOrder.length === targetOrder.length &&
    baseOrder.every((name, index) => targetOrder[index] === name)
  if (!sameOrder) {
    changes.reordered = targetOrder
  }
  return changes
}

function blocksEqual(
  before: PreviewBlock | undefined,
  after: PreviewBlock | undefined
): boolean {
  if (!before || !after) return false
  return (
    before.kind === after.kind &&
    before.text === after.text &&
    stableStringify(before.raw) === stableStringify(after.raw)
  )
}

/**
 * 首个可见消息变化及其块级位置。比较消息的完整结构化内容（含块原文），
 * 图片地址、块内缓存设置等不出现在拼接文本里的变化不会被判为无变化。
 * 末尾新增消息单独处理，在这里只比较两侧都存在的位置，避免把尾部追加
 * 误报成前缀变化。
 */
function firstMessageChange(
  base: PreviewMessage[],
  target: PreviewMessage[]
): {
  index: number
  base: PreviewMessage
  target: PreviewMessage
  blockIndex?: number
  before?: string
  after?: string
} | null {
  const limit = Math.min(base.length, target.length)
  for (let i = 0; i < limit; i += 1) {
    const b = base[i]
    const t = target[i]
    if (stableStringify(b.raw) === stableStringify(t.raw)) continue
    const blockCount = Math.max(b.blocks.length, t.blocks.length)
    for (let j = 0; j < blockCount; j += 1) {
      const bb = b.blocks[j]
      const tt = t.blocks[j]
      if (blocksEqual(bb, tt)) continue
      const textDiffers = (bb?.text ?? '') !== (tt?.text ?? '')
      return {
        index: i,
        base: b,
        target: t,
        blockIndex: j,
        before: textDiffers ? bb?.text : stableStringify(bb?.raw),
        after: textDiffers ? tt?.text : stableStringify(tt?.raw),
      }
    }
    return {
      index: i,
      base: b,
      target: t,
      before: stableStringify(b.raw),
      after: stableStringify(t.raw),
    }
  }
  return null
}

function pushToolSummaries(summaries: DiffSummary[], tools: ToolChangeSet) {
  if (tools.added.length > 0) {
    summaries.push({
      key: 'Tools added: {{names}}',
      params: { names: tools.added.join(', ') },
      tone: 'change',
      location: 'tools',
    })
  }
  if (tools.removed.length > 0) {
    summaries.push({
      key: 'Tools removed: {{names}}',
      params: { names: tools.removed.join(', ') },
      tone: 'change',
      location: 'tools',
    })
  }
  for (const rename of tools.renamed) {
    summaries.push({
      key: 'Tool renamed: {{before}} → {{after}}',
      params: { before: rename.before, after: rename.after },
      tone: 'change',
      location: `tools.${rename.after}`,
    })
  }
  for (const change of tools.descriptionChanged) {
    summaries.push({
      key: 'Tool description changed: {{name}}',
      params: { name: change.name },
      tone: 'change',
      location: `tools.${change.name}.description`,
      before: change.before,
      after: change.after,
    })
  }
  for (const change of tools.schemaChanged) {
    summaries.push({
      key: 'Tool definition changed: {{name}}',
      params: { name: change.name },
      tone: 'change',
      location: `tools.${change.name}`,
      before: change.before,
      after: change.after,
    })
  }
  for (const change of tools.configChanged) {
    summaries.push({
      key: 'Tool settings changed: {{name}}',
      params: { name: change.name },
      tone: 'change',
      location: `tools.${change.name}`,
      before: change.before,
      after: change.after,
    })
  }
  if (tools.reordered.length > 0) {
    summaries.push({
      key: 'The same tool definitions are now in a different order: {{names}}',
      params: { names: tools.reordered.join(', ') },
      tone: 'change',
      location: 'tools',
    })
  }
}

function changedFieldSummaries(
  summaries: DiffSummary[],
  base: Record<string, unknown>,
  target: Record<string, unknown>,
  keyTemplate: string,
  tone: DiffTone
): boolean {
  const keys = new Set([...Object.keys(base), ...Object.keys(target)])
  let changed = false
  for (const key of keys) {
    if (stableStringify(base[key]) === stableStringify(target[key])) {
      continue
    }
    const before = JSON.stringify(base[key], null, 2) ?? ''
    const after = JSON.stringify(target[key], null, 2) ?? ''
    changed = true
    summaries.push({
      key: keyTemplate,
      params: { field: key },
      tone,
      location: key,
      before,
      after,
    })
  }
  return changed
}

/**
 * 生成差异摘要。base 为所选历史请求，target 为本次低命中请求。
 * 只报告观测到的事实；疑似影响以 tone='cause' 单独标注。
 */
export function diffNormalizedRequests(
  base: NormalizedRequestPreview,
  target: NormalizedRequestPreview,
  baseRaw: string,
  targetRaw: string
): RequestDiffResult {
  const summaries: DiffSummary[] = []
  let visibleChange = false

  if (base.protocol !== target.protocol) {
    summaries.push({
      key: 'The two requests use different request formats',
      tone: 'neutral',
      before: base.protocol,
      after: target.protocol,
    })
    visibleChange = true
  }

  // 指令
  let instructionsChanged = false
  const instructionLimit = Math.min(
    base.instructions.length,
    target.instructions.length
  )
  for (let i = 0; i < instructionLimit; i += 1) {
    if (base.instructions[i] === target.instructions[i]) continue
    summaries.push({
      key: 'The instructions differ at segment {{index}}',
      params: { index: i + 1 },
      tone: 'change',
      location: `instructions[${i}]`,
      before: base.instructions[i],
      after: target.instructions[i],
    })
    visibleChange = true
    instructionsChanged = true
    break
  }
  if (target.instructions.length > instructionLimit) {
    summaries.push({
      key: 'The request adds {{count}} instruction segment(s)',
      params: { count: target.instructions.length - instructionLimit },
      tone: 'change',
      location: `instructions[${instructionLimit}]`,
    })
    visibleChange = true
    instructionsChanged = true
  } else if (base.instructions.length > instructionLimit) {
    summaries.push({
      key: 'The request removes {{count}} instruction segment(s)',
      params: { count: base.instructions.length - instructionLimit },
      tone: 'change',
      location: `instructions[${instructionLimit}]`,
    })
    visibleChange = true
    instructionsChanged = true
  }

  // Tools
  const toolChanges = compareTools(base.tools, target.tools)
  pushToolSummaries(summaries, toolChanges)
  const toolsChanged =
    toolChanges.added.length > 0 ||
    toolChanges.removed.length > 0 ||
    toolChanges.renamed.length > 0 ||
    toolChanges.descriptionChanged.length > 0 ||
    toolChanges.schemaChanged.length > 0 ||
    toolChanges.configChanged.length > 0 ||
    toolChanges.reordered.length > 0
  if (toolsChanged) {
    visibleChange = true
  }

  // 消息
  const change = firstMessageChange(base.messages, target.messages)
  const tailAppendedOnly =
    !change &&
    !instructionsChanged &&
    !toolsChanged &&
    target.messages.length > base.messages.length
  if (change) {
    const isBlockLevel = typeof change.blockIndex === 'number'
    summaries.push({
      key: isBlockLevel
        ? 'The first visible change is message {{index}}, block {{block}}'
        : 'The first visible change is message {{index}}',
      params: isBlockLevel
        ? { index: change.index + 1, block: (change.blockIndex ?? 0) + 1 }
        : { index: change.index + 1 },
      tone: 'change',
      location: isBlockLevel
        ? `messages[${change.index}].blocks[${change.blockIndex}]`
        : `messages[${change.index}]`,
      before: change.before ?? change.base.text,
      after: change.after ?? change.target.text,
    })
    if (change.base.role !== change.target.role) {
      summaries.push({
        key: 'The message role changed at message {{index}}',
        params: { index: change.index + 1 },
        tone: 'change',
        location: `messages[${change.index}].role`,
        before: change.base.role,
        after: change.target.role,
      })
    }
    const shared = Math.min(change.index, base.messages.length)
    if (shared > 0) {
      summaries.push({
        key: 'The first {{count}} visible message(s) are unchanged',
        params: { count: shared },
        tone: 'neutral',
        location: `messages[0]`,
      })
    }
    visibleChange = true
  } else if (tailAppendedOnly) {
    summaries.push({
      key: 'All earlier visible content is preserved; {{count}} message(s) were appended at the end',
      params: { count: target.messages.length - base.messages.length },
      tone: 'cause',
      location: `messages[${base.messages.length}]`,
    })
    summaries.push({
      key: 'The low hit rate may simply come from the newly appended content being larger than the cached prefix',
      tone: 'cause',
    })
    visibleChange = true
  } else if (target.messages.length > base.messages.length) {
    // 指令或工具也有变化时，新增尾部消息只作为事实报告，不把低命中
    // 归因给尾部占比
    summaries.push({
      key: '{{count}} message(s) were appended at the end',
      params: { count: target.messages.length - base.messages.length },
      tone: 'neutral',
      location: `messages[${base.messages.length}]`,
    })
    visibleChange = true
  } else if (base.messages.length > target.messages.length) {
    summaries.push({
      key: 'All earlier visible content is preserved; {{count}} message(s) at the end are no longer present',
      params: { count: base.messages.length - target.messages.length },
      tone: 'change',
      location: `messages[${target.messages.length}]`,
    })
    visibleChange = true
  }

  // 缓存设置与断点
  if (base.cacheBreakpoints !== target.cacheBreakpoints) {
    summaries.push({
      key: 'The number of cache breakpoints changed from {{before}} to {{after}}',
      params: { before: base.cacheBreakpoints, after: target.cacheBreakpoints },
      tone: 'cause',
      location: 'cache_control',
    })
    visibleChange = true
  } else if (
    base.cacheBreakpointDetails.some(
      (detail, index) => detail !== target.cacheBreakpointDetails[index]
    )
  ) {
    // 数量不变但位置或配置（如 TTL）变化，同样会改变缓存前缀
    summaries.push({
      key: 'Cache breakpoint positions or settings changed',
      tone: 'cause',
      location: 'cache_control',
      before: base.cacheBreakpointDetails.join('\n'),
      after: target.cacheBreakpointDetails.join('\n'),
    })
    visibleChange = true
  }
  const cacheChanged = changedFieldSummaries(
    summaries,
    base.cacheSettings,
    target.cacheSettings,
    'Cache setting changed: {{field}}',
    'cause'
  )
  if (cacheChanged) visibleChange = true

  // 其他相关设置
  const otherChanged = changedFieldSummaries(
    summaries,
    base.otherSettings,
    target.otherSettings,
    'Request setting changed: {{field}}',
    'neutral'
  )
  if (otherChanged) visibleChange = true

  // 逐项比较覆盖不到的结构化差异必须作为变化报告，不能宣称只有序列化不同
  const structuralEqual =
    stableStringify(base.raw) === stableStringify(target.raw)
  if (!visibleChange && !structuralEqual) {
    summaries.push({
      key: 'Request content changed in a way not classified above',
      tone: 'change',
    })
    visibleChange = true
  }

  const serializationOnly = !visibleChange && baseRaw !== targetRaw
  if (serializationOnly) {
    summaries.push({
      key: 'Only formatting or key order differs; this is not evidence that the cache was invalidated',
      tone: 'neutral',
    })
  }
  if (!visibleChange) {
    summaries.push({
      key: 'No visible request change was found. The miss may still come from cache expiry, routing or keys, or upstream-only content.',
      tone: 'cause',
    })
  }

  return {
    summaries,
    serializationOnly,
    noVisibleChange: !visibleChange,
    tailAppendedOnly,
  }
}
