import type { StreamEvent } from './api'

// The /api/events stream of one address. The browser's EventSource resumes
// on its own with Last-Event-ID after a network drop; when the bridge
// refuses a stream (429 at the cap, 5xx) the EventSource closes for good,
// so this reopens it with ?after=<last id> on a growing delay.

export type StreamStatus = 'connecting' | 'live' | 'reconnecting'

export interface StreamHandlers {
  // backlog is true for the events the first connection starts with; events
  // caught up after a reconnect are new to the app.
  event: (e: StreamEvent, backlog: boolean) => void
  // reset: the bridge no longer holds every event after the last id seen.
  reset: () => void
  status: (s: StreamStatus) => void
}

type ES = Pick<EventSource, 'addEventListener' | 'close' | 'readyState' | 'onerror' | 'onmessage'>
export type EventSourceCtor = new (url: string) => ES

// compareIds orders event ids by chain position.
export function compareIds(a: string, b: string): number {
  const x = a.split(':').map(Number)
  const y = b.split(':').map(Number)
  for (let i = 0; i < 3; i++) {
    const d = (x[i] ?? 0) - (y[i] ?? 0)
    if (d !== 0) return d
  }
  return 0
}

export function openEventStream(
  address: string,
  h: StreamHandlers,
  { Source = globalThis.EventSource as EventSourceCtor | undefined, delays = [1000, 3000, 10000, 30000] } = {},
): () => void {
  let last = ''
  let es: ES | null = null
  let timer: ReturnType<typeof setTimeout> | undefined
  let failures = 0
  let closed = false
  let everReady = false

  const open = () => {
    if (closed || !Source) return
    const url = '/api/events?address=' + encodeURIComponent(address) + (last ? '&after=' + encodeURIComponent(last) : '')
    h.status(failures === 0 && !last ? 'connecting' : 'reconnecting')
    const s = new Source(url)
    es = s
    s.onmessage = (m: MessageEvent<string>) => {
      let e: StreamEvent
      try {
        e = JSON.parse(m.data) as StreamEvent
      } catch {
        return
      }
      if (last && compareIds(e.id, last) <= 0) return
      last = e.id
      h.event(e, !everReady)
    }
    s.addEventListener('ready', () => {
      everReady = true
      failures = 0
      h.status('live')
    })
    s.addEventListener('reset', () => h.reset())
    s.onerror = () => {
      // The EventSource's own reconnect runs only while it is CONNECTING.
      if (s.readyState === 2) {
        s.close()
        const d = delays[Math.min(failures, delays.length - 1)]!
        failures++
        h.status('reconnecting')
        timer = setTimeout(open, d)
      } else {
        h.status('reconnecting')
      }
    }
  }
  open()
  return () => {
    closed = true
    clearTimeout(timer)
    es?.close()
  }
}
