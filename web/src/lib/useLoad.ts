import { useCallback, useEffect, useEffectEvent, useState } from 'react'

export interface Loaded<T> {
  data: T | undefined
  error: unknown
  loading: boolean // no result yet for the current key
  reload: () => void
}

// useLoad runs load whenever key changes (null: nothing to load) and on
// reload(); a reload keeps the previous data while it runs.
export function useLoad<T>(key: string | null, load: () => Promise<T>): Loaded<T> {
  const [n, setN] = useState(0)
  const [state, setState] = useState<{ tag: string; data?: T; error?: unknown }>({ tag: '' })
  const fetchIt = useEffectEvent(load)
  const tag = key === null ? '' : key + '#' + n

  useEffect(() => {
    if (key === null) return
    let live = true
    const t = key + '#' + n
    fetchIt().then(
      (data) => live && setState({ tag: t, data }),
      (error: unknown) => live && setState((s) => ({ tag: t, data: s.data, error })),
    )
    return () => {
      live = false
    }
  }, [key, n])

  const reload = useCallback(() => setN((x) => x + 1), [])
  const sameKey = key !== null && state.tag.startsWith(key + '#')
  return {
    data: sameKey ? state.data : undefined,
    error: state.tag === tag ? state.error : undefined,
    loading: key !== null && !sameKey,
    reload,
  }
}
