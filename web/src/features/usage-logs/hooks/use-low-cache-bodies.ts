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
import { useCallback, useEffect, useRef, useState } from 'react'

import { getLowCacheRequestBody } from '../api'
import type { LowCacheBodySource, LowCacheRequestBodyData } from '../types'

export type LowCacheBodyLoadState = 'loading' | 'ready' | 'error'

export interface LowCacheBodyEntry {
  state: LowCacheBodyLoadState
  data: LowCacheRequestBodyData | null
  error: string
}

export function lowCacheBodyKey(
  itemId: string,
  source: LowCacheBodySource
): string {
  return `${itemId}\u0000${source}`
}

/**
 * 按需读取诊断包内某一项、某一来源的正文。正文只在用户实际查看或比较时
 * 读取，关闭弹窗或切换请求时整表清空并中止在途请求，迟到响应不会恢复正文。
 * 包级元数据（items、状态等）独立于正文缓存维护：任何一次成功响应都会
 * 刷新它，避免某个来源缓存着 pending 快照时把整个包误当成还在写入。
 * 包进入终态后仍显示待写入的来源（过期快照或写盘未完成）会延迟重读。
 */
export function useLowCacheBodies(requestId: string, open: boolean) {
  const [entries, setEntries] = useState<Record<string, LowCacheBodyEntry>>({})
  const [meta, setMeta] = useState<LowCacheRequestBodyData | null>(null)
  const entriesRef = useRef<Record<string, LowCacheBodyEntry>>({})
  const metaRef = useRef<LowCacheRequestBodyData | null>(null)
  const controllers = useRef(new Map<string, AbortController>())
  const openRef = useRef(open)
  openRef.current = open

  const abortAll = useCallback(() => {
    for (const controller of controllers.current.values()) {
      controller.abort()
    }
    controllers.current.clear()
  }, [])

  const load = useCallback(
    (itemId: string, source: LowCacheBodySource) => {
      if (!openRef.current || !requestId) return
      const key = lowCacheBodyKey(itemId, source)
      if (controllers.current.has(key)) return
      const controller = new AbortController()
      controllers.current.set(key, controller)
      const loading: LowCacheBodyEntry = {
        state: 'loading',
        data: entriesRef.current[key]?.data ?? null,
        error: '',
      }
      entriesRef.current = { ...entriesRef.current, [key]: loading }
      setEntries(entriesRef.current)
      getLowCacheRequestBody(requestId, {
        signal: controller.signal,
        itemId,
        source,
      })
        .then((payload) => {
          if (controller.signal.aborted) return
          const ready: LowCacheBodyEntry = {
            state: 'ready',
            data: payload,
            error: '',
          }
          entriesRef.current = { ...entriesRef.current, [key]: ready }
          setEntries(entriesRef.current)
          controllers.current.delete(key)
          // 包级元数据以最近一次成功响应为准；pending 只是写入中的快照，
          // 不能用旧 pending 回退已经明确的包状态
          const previous = metaRef.current
          if (
            !previous ||
            payload.state !== 'pending' ||
            previous.state === 'pending'
          ) {
            metaRef.current = payload
            setMeta(payload)
          }
        })
        .catch((error: unknown) => {
          if (controller.signal.aborted) return
          const failed: LowCacheBodyEntry = {
            state: 'error',
            data: null,
            error: error instanceof Error ? error.message : String(error),
          }
          entriesRef.current = { ...entriesRef.current, [key]: failed }
          setEntries(entriesRef.current)
          controllers.current.delete(key)
        })
    },
    [requestId]
  )

  const ensureLoad = useCallback(
    (itemId: string, source: LowCacheBodySource) => {
      const key = lowCacheBodyKey(itemId, source)
      if (entriesRef.current[key]) return
      load(itemId, source)
    },
    [load]
  )

  useEffect(() => {
    // 包进入终态后仍显示待写入的来源，要么是终态前处理、迟到送达的过期
    // 快照，要么正文确实仍在写盘；延迟重读以拿到最新状态，同时避免按
    // 网络往返速度空转轮询
    if (!open || !meta || meta.state === 'pending') return
    const staleKeys = Object.keys(entriesRef.current).filter((key) => {
      const entry = entriesRef.current[key]
      return entry.state === 'ready' && entry.data?.body_state === 'pending'
    })
    if (staleKeys.length === 0) return
    const timer = setTimeout(() => {
      for (const key of staleKeys) {
        const separator = key.indexOf('\u0000')
        if (separator < 0) continue
        load(
          key.slice(0, separator),
          key.slice(separator + 1) as LowCacheBodySource
        )
      }
    }, 1000)
    return () => clearTimeout(timer)
  }, [entries, load, meta, open])

  useEffect(() => {
    // 关闭时清空全部正文并中止在途请求；不写入任何浏览器持久化存储
    if (open) return
    abortAll()
    entriesRef.current = {}
    metaRef.current = null
    setEntries({})
    setMeta(null)
  }, [abortAll, open])

  useEffect(() => {
    // 切换到另一条请求时不能沿用上一条的正文
    return () => {
      abortAll()
      entriesRef.current = {}
      metaRef.current = null
      setEntries({})
      setMeta(null)
    }
  }, [abortAll, requestId])

  return { entries, meta, load, ensureLoad }
}
