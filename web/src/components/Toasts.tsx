import { Link } from 'react-router'
import { useActivity } from '../activity'
import { describe } from '../lib/activity'
import { useWallet } from '../wallet'
import { EventIcon } from './EventIcon'

// Toasts shows live escrow events as they land.
export function Toasts() {
  const { toasts, dismiss } = useActivity()
  const { address, cfg } = useWallet()
  if (toasts.length === 0) return null
  return (
    <div className="pointer-events-none fixed right-4 bottom-4 z-30 flex w-[min(24rem,calc(100vw-2rem))] flex-col gap-2" aria-live="polite">
      {toasts.map((t) => {
        const d = describe(t.event, { me: address ?? '', agents: cfg?.agents })
        return (
          <div
            key={t.key}
            role="status"
            className="toast-in pointer-events-auto flex items-start gap-3 rounded-xl border border-border bg-surface/95 p-3 shadow-lg shadow-black/20 backdrop-blur"
          >
            <EventIcon kind={d.kind} tone={d.tone} />
            <div className="min-w-0 flex-1">
              <p className="text-sm font-medium">{d.title}</p>
              {(d.detail || d.grant) && <p className="truncate text-xs text-muted">{[d.grant && 'Grant #' + d.grant, d.detail].filter(Boolean).join(' · ')}</p>}
              {d.link && (
                <Link to={d.link} onClick={() => dismiss(t.key)} className="mt-1 inline-block text-xs font-medium text-accent hover:underline">
                  {t.event.type === 'ApprovalRequested' ? 'Review' : 'View'}
                </Link>
              )}
            </div>
            <button
              type="button"
              onClick={() => dismiss(t.key)}
              className="cursor-pointer rounded p-1 text-muted hover:bg-surface-2 hover:text-fg"
              aria-label="Dismiss"
            >
              <svg viewBox="0 0 16 16" className="size-3.5" aria-hidden>
                <path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
              </svg>
            </button>
          </div>
        )
      })}
    </div>
  )
}
