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
 * 只读的结构化请求预览：按协议把请求解析为指令、工具定义、有序消息与其他
 * 参数。未知字段与多模态块原样保留，不请求远程资源，不做任何改写。
 */

export type PreviewSectionKind =
  | 'text'
  | 'tool_call'
  | 'tool_result'
  | 'image'
  | 'unknown'

export interface PreviewBlock {
  kind: PreviewSectionKind
  /** 归一化后的可见文本，用于前缀比较 */
  text: string
  raw?: unknown
}

export interface PreviewMessage {
  index: number
  role: string
  /** 各块文本按原顺序拼接，保留空白与换行 */
  text: string
  blocks: PreviewBlock[]
  /** 原始消息对象，用于块级文本覆盖不到的结构化比较 */
  raw: unknown
}

export interface PreviewTool {
  name: string
  description: string
  /** 归一化后的 schema 文本，用于比较；不是原文字节比较 */
  schemaText: string
  raw: unknown
}

export interface NormalizedRequestPreview {
  protocol: 'openai_chat' | 'openai_responses' | 'claude' | 'gemini' | 'unknown'
  instructions: string[]
  tools: PreviewTool[]
  messages: PreviewMessage[]
  /** 顶层缓存相关字段，如 prompt_cache_key、cache_ttl */
  cacheSettings: Record<string, unknown>
  /** 消息与工具内部的 cache_control 断点总数 */
  cacheBreakpoints: number
  /** 每个断点的位置与配置描述，用于比较断点位置与 TTL 等设置 */
  cacheBreakpointDetails: string[]
  /** 其余顶层请求参数，如 tool_choice、response_format、reasoning */
  otherSettings: Record<string, unknown>
  raw: unknown
}

type JsonObject = Record<string, unknown>

const CACHE_SETTING_KEYS = new Set([
  'cache_control',
  'prompt_cache_key',
  'cache_ttl',
  'cache_creation',
  'caching',
  'prompt_caching',
])

function isObject(value: unknown): value is JsonObject {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function objectField(obj: JsonObject, key: string): JsonObject | null {
  const value = obj[key]
  return isObject(value) ? value : null
}

function asString(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

/**
 * 与对象键顺序无关的确定性序列化。字符串走 JSON 转义并带类型标记，
 * 避免 ["red,green"] 与 ["red","green"]、1 与 "1" 这类真实差异被吞掉。
 */
export function stableStringify(value: unknown): string {
  if (value === undefined) return 'undefined'
  if (value === null) return 'null'
  if (typeof value === 'string') return JSON.stringify(value)
  if (typeof value === 'number' || typeof value === 'boolean') {
    return JSON.stringify(value)
  }
  if (Array.isArray(value)) {
    return `[${value.map((item) => stableStringify(item)).join(',')}]`
  }
  if (isObject(value)) {
    const keys = Object.keys(value).sort()
    return `{${keys
      .map((key) => `${JSON.stringify(key)}:${stableStringify(value[key])}`)
      .join(',')}}`
  }
  return String(value)
}

/**
 * 收集全部 cache_control 断点的位置与配置描述。位置取自遍历路径，
 * 因此把断点在块间移动、修改 TTL 都会改变结果，而不只是总数变化。
 * 对象键按字典序遍历，遍历结果与 JSON 键顺序无关，仅调整键顺序不会被
 * 误判为断点变化。
 */
function collectCacheBreakpoints(root: unknown): {
  count: number
  details: string[]
} {
  const details: string[] = []
  const walk = (value: unknown, path: string) => {
    if (Array.isArray(value)) {
      value.forEach((item, index) => walk(item, `${path}[${index}]`))
      return
    }
    if (!isObject(value)) return
    for (const key of Object.keys(value).sort()) {
      const child = value[key]
      const childPath = path ? `${path}.${key}` : key
      if (key === 'cache_control') {
        details.push(`${childPath}=${stableStringify(child)}`)
        continue
      }
      if (typeof child === 'object' && child !== null) walk(child, childPath)
    }
  }
  walk(root, '')
  return { count: details.length, details }
}

function splitCacheSettings(obj: JsonObject): {
  cache: Record<string, unknown>
  other: Record<string, unknown>
} {
  const cache: Record<string, unknown> = {}
  const other: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(obj)) {
    if (CACHE_SETTING_KEYS.has(key)) {
      cache[key] = value
    } else {
      other[key] = value
    }
  }
  return { cache, other }
}

/** 只读取顶层字段与消息结构，避免为大型请求构建多余对象。 */
export function parseNormalizedRequest(body: string): NormalizedRequestPreview {
  let parsed: unknown
  try {
    parsed = JSON.parse(body)
  } catch {
    return unknownPreview(body)
  }
  if (!isObject(parsed)) {
    return unknownPreview(body, parsed)
  }
  if (Array.isArray(parsed.contents)) {
    return geminiPreview(parsed)
  }
  if (
    typeof parsed.input !== 'undefined' ||
    typeof parsed.instructions === 'string'
  ) {
    return responsesPreview(parsed)
  }
  if (Array.isArray(parsed.messages)) {
    return looksLikeClaudeRequest(parsed)
      ? claudePreview(parsed)
      : openaiChatPreview(parsed)
  }
  return unknownPreview(body, parsed)
}

function unknownPreview(
  body: string,
  parsed?: unknown
): NormalizedRequestPreview {
  return {
    protocol: 'unknown',
    instructions: [],
    tools: [],
    messages: [
      {
        index: 0,
        role: 'request',
        text: body,
        blocks: [{ kind: 'unknown', text: body, raw: parsed }],
        raw: parsed ?? body,
      },
    ],
    cacheSettings: {},
    cacheBreakpoints: 0,
    cacheBreakpointDetails: [],
    otherSettings: {},
    raw: parsed ?? body,
  }
}

/**
 * Claude 与 OpenAI Chat 都以 messages 为主体；仅当出现 anthropic_version、
 * 顶层 system、input_schema 工具或 Claude 专有内容块时才按 Claude 解释。
 */
function looksLikeClaudeRequest(obj: JsonObject): boolean {
  if (typeof obj.anthropic_version === 'string') return true
  if (typeof obj.system !== 'undefined') return true
  if (Array.isArray(obj.tools)) {
    const hasSchema = obj.tools.some(
      (tool) => isObject(tool) && typeof tool.input_schema !== 'undefined'
    )
    if (hasSchema) return true
  }
  const messages = Array.isArray(obj.messages) ? obj.messages : []
  return messages.some((message) => {
    if (!isObject(message) || !Array.isArray(message.content)) return false
    return message.content.some((block) => {
      if (!isObject(block)) return false
      return (
        block.type === 'tool_use' ||
        block.type === 'tool_result' ||
        block.type === 'thinking'
      )
    })
  })
}

function imageBlockText(block: JsonObject): string {
  const source = objectField(block, 'source')
  const imageUrl = objectField(block, 'image_url')
  const mediaType = asString(source?.media_type) || asString(block.media_type)
  const url = asString(source?.url) || asString(imageUrl?.url)
  if (mediaType) return `${mediaType} image`
  if (url) return url
  return 'image'
}

function contentBlocksToPreview(content: unknown): {
  text: string
  blocks: PreviewBlock[]
} {
  if (typeof content === 'string') {
    return { text: content, blocks: [{ kind: 'text', text: content }] }
  }
  const blocks: PreviewBlock[] = []
  const texts: string[] = []
  if (Array.isArray(content)) {
    for (const block of content) {
      if (!isObject(block)) {
        const text = stableStringify(block)
        texts.push(text)
        blocks.push({ kind: 'unknown', text, raw: block })
        continue
      }
      const type = asString(block.type)
      if (type === 'text' || type === 'input_text' || type === 'output_text') {
        const text = asString(block.text)
        texts.push(text)
        blocks.push({ kind: 'text', text, raw: block })
      } else if (type === 'tool_use' || type === 'function_call') {
        const text = `${asString(block.name)} ${stableStringify(block.input ?? block.arguments)}`
        texts.push(text)
        blocks.push({ kind: 'tool_call', text, raw: block })
      } else if (
        type === 'tool_result' ||
        type === 'function_call_output' ||
        type === 'custom_tool_call_output'
      ) {
        const inner = block.content
        const text = Array.isArray(inner)
          ? inner.map((part) => stableStringify(part)).join('\n')
          : stableStringify(inner)
        texts.push(text)
        blocks.push({ kind: 'tool_result', text, raw: block })
      } else if (
        type === 'image' ||
        type === 'input_image' ||
        type === 'image_url'
      ) {
        blocks.push({ kind: 'image', text: imageBlockText(block), raw: block })
      } else {
        const text = `[${type || 'unknown'}] ${stableStringify(block)}`
        texts.push(text)
        blocks.push({ kind: 'unknown', text, raw: block })
      }
    }
  } else if (typeof content !== 'undefined' && content !== null) {
    const text = stableStringify(content)
    texts.push(text)
    blocks.push({ kind: 'unknown', text, raw: content })
  }
  return { text: texts.join('\n'), blocks }
}

function toolsFrom(
  rawTools: unknown,
  nameOf: (tool: JsonObject) => string,
  schemaOf: (tool: JsonObject) => unknown
): PreviewTool[] {
  if (!Array.isArray(rawTools)) return []
  const tools: PreviewTool[] = []
  for (const tool of rawTools) {
    if (!isObject(tool)) continue
    tools.push({
      name: nameOf(tool),
      description: asString(tool.description),
      schemaText: stableStringify(schemaOf(tool)),
      raw: tool,
    })
  }
  return tools
}

function geminiTools(rawTools: unknown): PreviewTool[] {
  if (!Array.isArray(rawTools)) return []
  const tools: PreviewTool[] = []
  for (const wrapper of rawTools) {
    if (!isObject(wrapper)) continue
    const declarations = Array.isArray(wrapper.functionDeclarations)
      ? wrapper.functionDeclarations
      : []
    for (const declaration of declarations) {
      if (!isObject(declaration)) continue
      tools.push({
        name: asString(declaration.name) || 'unknown',
        description: asString(declaration.description),
        schemaText: stableStringify(declaration.parameters),
        raw: declaration,
      })
    }
  }
  return tools
}

function commonFields(
  obj: JsonObject,
  excluded: string[]
): {
  cacheSettings: Record<string, unknown>
  otherSettings: Record<string, unknown>
} {
  const rest: JsonObject = {}
  for (const [key, value] of Object.entries(obj)) {
    if (excluded.includes(key)) continue
    rest[key] = value
  }
  const { cache, other } = splitCacheSettings(rest)
  return { cacheSettings: cache, otherSettings: other }
}

function openaiChatPreview(obj: JsonObject): NormalizedRequestPreview {
  const instructions: string[] = []
  const messages: PreviewMessage[] = []
  const rawMessages = Array.isArray(obj.messages) ? obj.messages : []
  let index = 0
  for (const message of rawMessages) {
    if (!isObject(message)) continue
    const role = asString(message.role) || 'user'
    const content = contentBlocksToPreview(message.content)
    if (role === 'system' || role === 'developer') {
      instructions.push(content.text)
    }
    const toolCalls: unknown[] = Array.isArray(message.tool_calls)
      ? message.tool_calls
      : []
    if (toolCalls.length === 0 && isObject(message.function_call)) {
      toolCalls.push(message.function_call)
    }
    for (const call of toolCalls) {
      if (!isObject(call)) continue
      const fn = objectField(call, 'function') ?? call
      const text = `${asString(fn.name)} ${stableStringify(fn.arguments)}`
      content.blocks.push({ kind: 'tool_call', text, raw: call })
      content.text = content.text ? `${content.text}\n${text}` : text
    }
    messages.push({
      index: index++,
      role,
      text: content.text,
      blocks: content.blocks,
      raw: message,
    })
  }
  const settings = commonFields(obj, ['messages', 'tools', 'model', 'stream'])
  const breakpoints = collectCacheBreakpoints(obj)
  return {
    protocol: 'openai_chat',
    instructions,
    tools: toolsFrom(
      obj.tools,
      (tool) => {
        const fn = objectField(tool, 'function')
        return asString(fn?.name) || asString(tool.name) || 'unknown'
      },
      (tool) => objectField(tool, 'function') ?? tool
    ),
    messages,
    cacheSettings: settings.cacheSettings,
    cacheBreakpoints: breakpoints.count,
    cacheBreakpointDetails: breakpoints.details,
    otherSettings: settings.otherSettings,
    raw: obj,
  }
}

function responsesPreview(obj: JsonObject): NormalizedRequestPreview {
  const instructions: string[] = []
  if (typeof obj.instructions === 'string') {
    instructions.push(obj.instructions)
  }
  const messages: PreviewMessage[] = []
  let index = 0
  if (typeof obj.input === 'string') {
    messages.push({
      index: index++,
      role: 'user',
      text: obj.input,
      blocks: [{ kind: 'text', text: obj.input }],
      raw: obj.input,
    })
  } else if (Array.isArray(obj.input)) {
    for (const item of obj.input) {
      if (!isObject(item)) continue
      const type = asString(item.type) || 'message'
      if (type === 'message') {
        const content = contentBlocksToPreview(item.content)
        messages.push({
          index: index++,
          role: asString(item.role) || 'user',
          text: content.text,
          blocks: content.blocks,
          raw: item,
        })
      } else if (type === 'function_call' || type === 'custom_tool_call') {
        const text = `${asString(item.name)} ${stableStringify(item.arguments ?? item.input)}`
        messages.push({
          index: index++,
          role: 'tool_call',
          text,
          blocks: [{ kind: 'tool_call', text, raw: item }],
          raw: item,
        })
      } else if (
        type === 'function_call_output' ||
        type === 'custom_tool_call_output'
      ) {
        const text = stableStringify(item.output)
        messages.push({
          index: index++,
          role: 'tool_result',
          text,
          blocks: [{ kind: 'tool_result', text, raw: item }],
          raw: item,
        })
      } else {
        const text = stableStringify(item)
        messages.push({
          index: index++,
          role: type,
          text,
          blocks: [{ kind: 'unknown', text, raw: item }],
          raw: item,
        })
      }
    }
  } else if (isObject(obj.input)) {
    const text = stableStringify(obj.input)
    messages.push({
      index: index++,
      role: 'user',
      text,
      blocks: [{ kind: 'unknown', text, raw: obj.input }],
      raw: obj.input,
    })
  }
  const settings = commonFields(obj, [
    'input',
    'instructions',
    'tools',
    'model',
    'stream',
  ])
  const breakpoints = collectCacheBreakpoints(obj)
  return {
    protocol: 'openai_responses',
    instructions,
    tools: toolsFrom(
      obj.tools,
      (tool) => {
        const fn = objectField(tool, 'function')
        return asString(tool.name) || asString(fn?.name) || 'unknown'
      },
      (tool) => tool.parameters ?? tool
    ),
    messages,
    cacheSettings: settings.cacheSettings,
    cacheBreakpoints: breakpoints.count,
    cacheBreakpointDetails: breakpoints.details,
    otherSettings: settings.otherSettings,
    raw: obj,
  }
}

function claudePreview(obj: JsonObject): NormalizedRequestPreview {
  const instructions: string[] = []
  const rawSystem = obj.system
  if (typeof rawSystem === 'string') {
    instructions.push(rawSystem)
  } else if (Array.isArray(rawSystem)) {
    instructions.push(contentBlocksToPreview(rawSystem).text)
  }
  const messages: PreviewMessage[] = []
  let index = 0
  const rawMessages = Array.isArray(obj.messages) ? obj.messages : []
  for (const message of rawMessages) {
    if (!isObject(message)) continue
    const content = contentBlocksToPreview(message.content)
    messages.push({
      index: index++,
      role: asString(message.role) || 'user',
      text: content.text,
      blocks: content.blocks,
      raw: message,
    })
  }
  const settings = commonFields(obj, [
    'messages',
    'system',
    'tools',
    'model',
    'stream',
  ])
  const breakpoints = collectCacheBreakpoints(obj)
  return {
    protocol: 'claude',
    instructions,
    tools: toolsFrom(
      obj.tools,
      (tool) => asString(tool.name) || 'unknown',
      (tool) => tool.input_schema ?? tool
    ),
    messages,
    cacheSettings: settings.cacheSettings,
    cacheBreakpoints: breakpoints.count,
    cacheBreakpointDetails: breakpoints.details,
    otherSettings: settings.otherSettings,
    raw: obj,
  }
}

function geminiPreview(obj: JsonObject): NormalizedRequestPreview {
  const instructions: string[] = []
  const rawSystem = obj.systemInstruction ?? obj.system_instruction
  if (isObject(rawSystem)) {
    const parts = Array.isArray(rawSystem.parts) ? rawSystem.parts : []
    const texts: string[] = []
    for (const part of parts) {
      if (isObject(part) && typeof part.text === 'string') {
        texts.push(part.text)
      }
    }
    if (texts.length > 0) instructions.push(texts.join('\n'))
  }
  const messages: PreviewMessage[] = []
  let index = 0
  const contents = Array.isArray(obj.contents) ? obj.contents : []
  for (const content of contents) {
    if (!isObject(content)) continue
    const parts = Array.isArray(content.parts) ? content.parts : []
    const blocks: PreviewBlock[] = []
    const texts: string[] = []
    for (const part of parts) {
      if (!isObject(part)) continue
      const call = objectField(part, 'functionCall')
      const response = objectField(part, 'functionResponse')
      if (typeof part.text === 'string') {
        texts.push(part.text)
        blocks.push({ kind: 'text', text: part.text, raw: part })
      } else if (call) {
        const text = `${asString(call.name)} ${stableStringify(call.args)}`
        texts.push(text)
        blocks.push({ kind: 'tool_call', text, raw: part })
      } else if (response) {
        const text = stableStringify(response.response)
        texts.push(text)
        blocks.push({ kind: 'tool_result', text, raw: part })
      } else if (part.inlineData || part.fileData) {
        blocks.push({ kind: 'image', text: 'image', raw: part })
      } else {
        const text = stableStringify(part)
        texts.push(text)
        blocks.push({ kind: 'unknown', text, raw: part })
      }
    }
    messages.push({
      index: index++,
      role: asString(content.role) || 'user',
      text: texts.join('\n'),
      blocks,
      raw: content,
    })
  }
  const settings = commonFields(obj, [
    'contents',
    'systemInstruction',
    'system_instruction',
    'tools',
  ])
  const breakpoints = collectCacheBreakpoints(obj)
  return {
    protocol: 'gemini',
    instructions,
    tools: geminiTools(obj.tools),
    messages,
    cacheSettings: settings.cacheSettings,
    cacheBreakpoints: breakpoints.count,
    cacheBreakpointDetails: breakpoints.details,
    otherSettings: settings.otherSettings,
    raw: obj,
  }
}

/** 供差异视图展开显示任意未知字段原文。 */
export function stringifyUnknown(value: unknown): string {
  if (typeof value === 'string') return value
  return JSON.stringify(value, null, 2) ?? ''
}
