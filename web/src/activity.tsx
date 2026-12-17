import { createContext, useCallback, useContext, useEffect, useEffectEvent, useMemo, useRef, useState, type ReactNode } from 'react'
import type { Approval, StreamEvent } from './lib/api'
import { compareIds, openEventStream, type EventSourceCtor, type StreamStatus } from './lib/events'
import { useWallet } from './wallet'

// The connected account's live escrow events: the feed for the activity
// page, toasts, and the signal pages reload on. Also the approvals waiting
// for this account, for the nav badge.

export const MAX_EVENTS = 300
const TOAST_MS = 6000
const MAX_TOASTS = 3

export interface Toast {
  key: string
  event: StreamEvent
}

export interface ActivityState {
  events: StreamEvent[] // newest first
  status: StreamStatus | 'off'
  loaded: boolean // the first backlog arrived
  approvals: Approval[] | null
  approvalsError: unknown
  reloadApprovals: () => void
  toasts: Toast[]
  dismiss: (key: string) => void
  // listen calls fn with each event that arrives after the first backlog,
  // and with a type "reset" event when the stream may have missed some.
  listen: (fn: (e: StreamEvent) => void) => () => void
}

const ActivityContext = createContext<ActivityState | null>(null)

const APPROVAL_TYPES = new Set(['ApprovalRequested', 'ApprovalGranted', 'ApprovalRejected', 'ApprovalExpired', 'ApprovalCancelled'])
// The bridge's approvals list lags the stream (a cache of a few seconds plus
// indexer lag): a live approval event re-reads it until the list agrees.
const SYNC_TRIES = 6
const SYNC_MS = 1500

interface Feed {
  addr: string
  events: StreamEvent[]
  status: StreamStatus
  loaded: boolean
}

interface Inbox {
  addr: string
  list: Approval[] | null
  error: unknown
}

// watch follows that account instead of the connected one.
export function ActivityProvider({ children, Source, watch }: { children: ReactNode; Source?: EventSourceCtor; watch?: string }) {
  const { api, address: me } = useWallet()
  const address = watch ?? me
  // State is tagged with the address it belongs to; another address reads
  // as empty.
  const [feed, setFeed] = useState<Feed | null>(null)
  const [inbox, setInbox] = useState<Inbox | null>(null)
  const [toasts, setToasts] = useState<Toast[]>([])
  const listeners = useRef(new Set<(e: StreamEvent) => void>())
  const seen = useRef(new Set<string>())
  const timers = useRef(new Map<string, ReturnType<typeof setTimeout>>())
  const syncs = useRef(new Set<ReturnType<typeof setTimeout>>())

  const dismiss = useCallback((key: string) => {
    clearTimeout(timers.current.get(key))
    timers.current.delete(key)
    setToasts((ts) => ts.filter((t) => t.key !== key))
  }, [])

  // loadApprovals reads the account's list; then (with until) reads again
  // while until says the list is not there yet, SYNC_TRIES reads at most.
  const loadApprovals = useCallback(
    (until?: (list: Approval[]) => boolean) => {
      if (!address) return
      const who = address
      const read = (tries: number) =>
        api.approvals(who).then(
          (r) => {
            setInbox({ addr: who, list: r.approvals, error: undefined })
            if (until && !until(r.approvals) && tries < SYNC_TRIES) {
              const t = setTimeout(() => {
                syncs.current.delete(t)
                read(tries + 1)
              }, SYNC_MS)
              syncs.current.add(t)
            }
          },
          (error: unknown) =>
            setInbox((i) => ({
              addr: who,
              list: i?.addr === who ? i.list : null,
              error,
            })),
        )
      read(1)
    },
    [api, address],
  )
  const reloadApprovals = useCallback(() => loadApprovals(), [loadApprovals])

  const onEvent = useEffectEvent((addr: string, e: StreamEvent, backlog: boolean) => {
    if (seen.current.has(e.id)) return
    seen.current.add(e.id)
    setFeed((f) => {
      const es = f?.addr === addr ? f.events : []
      const next = [e, ...es]
      if (es.length > 0 && compareIds(e.id, es[0]!.id) < 0) next.sort((a, b) => compareIds(b.id, a.id))
      return {
        addr,
        events: next.slice(0, MAX_EVENTS),
        status: f?.addr === addr ? f.status : 'connecting',
        loaded: f?.addr === addr && f.loaded,
      }
    })
    if (backlog) return
    for (const fn of listeners.current) fn(e)
    if (APPROVAL_TYPES.has(e.type)) {
      const task = e.attrs.task
      const pending = e.type === 'ApprovalRequested' && e.attrs.approver === addr
      loadApprovals(task ? (list) => list.some((a) => a.task === task) === pending : undefined)
    }
    const key = e.id
    setToasts((ts) => [...ts, { key, event: e }].slice(-MAX_TOASTS))
    timers.current.set(
      key,
      setTimeout(() => dismiss(key), TOAST_MS),
    )
  })

  useEffect(() => {
    seen.current = new Set()
    if (!address) return
    reloadApprovals()
    const addr = address
    const pendingSyncs = syncs.current
    const close = openEventStream(
      addr,
      {
        event: (e, backlog) => onEvent(addr, e, backlog),
        reset: () => {
          for (const fn of listeners.current) fn({ id: '', type: 'reset', height: 0, tx: '', attrs: {} })
        },
        status: (status) =>
          setFeed((f) => {
            const same = f?.addr === addr
            return {
              addr,
              events: same ? f.events : [],
              status,
              loaded: (same && f.loaded) || status === 'live',
            }
          }),
      },
      Source ? { Source } : {},
    )
    return () => {
      close()
      pendingSyncs.forEach(clearTimeout)
      pendingSyncs.clear()
    }
  }, [address, Source, reloadApprovals])

  useEffect(() => {
    const ts = timers.current
    return () => ts.forEach(clearTimeout)
  }, [])

  const listen = useCallback((fn: (e: StreamEvent) => void) => {
    listeners.current.add(fn)
    return () => {
      listeners.current.delete(fn)
    }
  }, [])

  const mine = feed && feed.addr === address ? feed : null
  const box = inbox && inbox.addr === address ? inbox : null
  const events = useMemo(() => mine?.events ?? [], [mine])
  const status: ActivityState['status'] = !address ? 'off' : (mine?.status ?? 'connecting')
  const loaded = mine?.loaded ?? false
  const approvals = box?.list ?? null
  const approvalsError = box?.error
  const value = useMemo<ActivityState>(
    () => ({
      events,
      status,
      loaded,
      approvals,
      approvalsError,
      reloadApprovals,
      toasts,
      dismiss,
      listen,
    }),
    [events, status, loaded, approvals, approvalsError, reloadApprovals, toasts, dismiss, listen],
  )
  return <ActivityContext.Provider value={value}>{children}</ActivityContext.Provider>
}

export function useActivity(): ActivityState {
  const v = useContext(ActivityContext)
  if (!v) throw new Error('useActivity outside ActivityProvider')
  return v
}

// useLiveReload calls reload (at most every 500 ms) when a live event
// matching match arrives; a reset always matches.
// Without an ActivityProvider it does nothing.
export function useLiveReload(match: (e: StreamEvent) => boolean, reload: () => void) {
  const listen = useContext(ActivityContext)?.listen
  const m = useEffectEvent(match)
  const r = useEffectEvent(reload)
  useEffect(() => {
    if (!listen) return
    let t: ReturnType<typeof setTimeout> | undefined
    const off = listen((e) => {
      if (e.type !== 'reset' && !m(e)) return
      clearTimeout(t)
      t = setTimeout(() => r(), 500)
    })
    return () => {
      off()
      clearTimeout(t)
    }
  }, [listen])
}
