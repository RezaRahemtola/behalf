import type { EventKind, EventTone } from '../lib/activity'
import { cn } from '../lib/cn'

const toneClass: Record<EventTone, string> = {
  neutral: 'bg-surface-2 text-muted',
  ok: 'bg-ok/15 text-ok',
  warn: 'bg-warn/15 text-warn',
  danger: 'bg-danger/15 text-danger',
  accent: 'bg-accent/15 text-accent',
}

const paths: Record<EventKind, string> = {
  grant: 'M8 3v10M3 8h10',
  delegate: 'M5 3v4a3 3 0 0 0 3 3h4M10 7.5 12.5 10 10 12.5',
  revoke: 'M4 4l8 8M12 4l-8 8',
  withdraw: 'M8 3v8M4.5 7.5 8 11l3.5-3.5M3.5 13h9',
  ap2: 'M4 8.5 6.5 11 12 5M8 1.8l5 2v4c0 3-2.2 5.2-5 6.4C5.2 13 3 10.8 3 7.8v-4z',
  hold: 'M8 4.5V8l2.5 1.5M8 14A6 6 0 1 0 8 2a6 6 0 0 0 0 12z',
  paid: 'M3.5 8.5 6.5 11.5 12.5 4.5',
  release: 'M4 8a4 4 0 1 1 1.2 2.8M4 12V8.5h3.5',
  blocked: 'M8 14A6 6 0 1 0 8 2a6 6 0 0 0 0 12zM3.8 3.8l8.4 8.4',
  ask: 'M8 9.5V9c0-1 1.8-1.4 1.8-2.8A1.8 1.8 0 0 0 6.2 6M8 11.8v.2M8 14A6 6 0 1 0 8 2a6 6 0 0 0 0 12z',
  approved: 'M3.5 8.5 6.5 11.5 12.5 4.5',
  rejected: 'M4.5 4.5l7 7M11.5 4.5l-7 7',
  expired: 'M8 4.5V8l2.5 1.5M8 14A6 6 0 1 0 8 2a6 6 0 0 0 0 12z',
}

export function EventIcon({ kind, tone, className }: { kind: EventKind; tone: EventTone; className?: string }) {
  return (
    <span className={cn('inline-flex size-8 shrink-0 items-center justify-center rounded-full', toneClass[tone], className)} aria-hidden>
      <svg viewBox="0 0 16 16" className="size-4">
        <path d={paths[kind]} fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    </span>
  )
}
