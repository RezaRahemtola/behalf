import { useCallback, useEffect, useEffectEvent, useState } from 'react'

export interface Loaded<T> {
  data: T | undefined
  error: unknown
  loading: boolean // no result yet for the current key
  reload: () => void
}

// RELOAD_RETRIES failed reloads are retried RELOAD_RETRY_MS apart: a reload
// keeps showing the previous data, so a failure would otherwise leave it
// stale with nothing on screen saying so.
export const RELOAD_RETRIES = 3
export const RELOAD_RETRY_MS = 2000

// useLoad runs load whenever key changes (null: nothing to load) and on
// reload(); a reload keeps the previous data while it runs.
export function useLoad<T>(key: string | null, load: () => Promise<T>): Loaded<T> {
  const [n, setN] = useState(0)
  const [state, setState] = useState<{ tag: string; data?: T; error?: unknown; failed?: number }>({ tag: '' })
  const fetchIt = useEffectEvent(load)
  const tag = key === null ? '' : key + '#' + n

  useEffect(() => {
    if (key === null) return
    let live = true
    const t = key + '#' + n
    fetchIt().then(
      (data) => live && setState({ tag: t, data }),
      (error: unknown) =>
        live && setState((s) => ({ tag: t, data: s.data, error, failed: s.tag.startsWith(key + '#') ? (s.failed ?? 0) + 1 : 0 })),
    )
    return () => {
      live = false
    }
  }, [key, n])

  const retry = state.tag === tag && state.error !== undefined && state.data !== undefined && (state.failed ?? 0) <= RELOAD_RETRIES
  useEffect(() => {
    if (!retry) return
    const t = setTimeout(() => setN((x) => x + 1), RELOAD_RETRY_MS)
    return () => clearTimeout(t)
  }, [retry, tag])

  const reload = useCallback(() => setN((x) => x + 1), [])
  const sameKey = key !== null && state.tag.startsWith(key + '#')
  return {
    data: sameKey ? state.data : undefined,
    error: state.tag === tag ? state.error : undefined,
    loading: key !== null && !sameKey,
    reload,
  }
}
