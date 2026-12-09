import { labelsFor } from '../lib/grantForm'
import { Link } from 'react-router'
import { useActivity } from '../activity'
import { describe } from '../lib/activity'
import { useWallet } from '../wallet'
import { EventIcon } from './EventIcon'
import { Icon } from './ui'

// Toasts shows live escrow events as they land.
export function Toasts() {
  const { toasts, dismiss } = useActivity()
  const { address, cfg } = useWallet()
  if (toasts.length === 0) return null
  return (
    <div className="pointer-events-none fixed right-4 bottom-4 z-30 flex w-[min(24rem,calc(100vw-2rem))] flex-col gap-2" aria-live="polite">
      {toasts.map((t) => {
        const d = describe(t.event, labelsFor(address ?? '', cfg))
        return (
          <div
            key={t.key}
            role="status"
            className="toast-in pointer-events-auto flex items-start gap-3 rounded-md border border-border bg-surface p-3 shadow-[0_8px_24px_rgba(30,34,60,0.12)]"
          >
            <EventIcon kind={d.kind} tone={d.tone} />
            <div className="min-w-0 flex-1">
              <p className="text-sm font-medium">{d.title}</p>
              {(d.detail || d.grant) && <p className="truncate text-13 text-muted">{[d.grant && 'Grant #' + d.grant, d.detail].filter(Boolean).join(' · ')}</p>}
              {d.link && (
                <Link to={d.link} onClick={() => dismiss(t.key)} className="link mt-1 inline-block text-13 font-medium">
                  {t.event.type === 'ApprovalRequested' ? 'Review' : 'View'}
                </Link>
              )}
            </div>
            <button
              type="button"
              onClick={() => dismiss(t.key)}
              className="cursor-pointer rounded-sm p-1 text-muted hover:bg-fill hover:text-fg"
              aria-label="Dismiss"
            >
              <Icon name="close" className="size-3.5" />
            </button>
          </div>
        )
      })}
    </div>
  )
}
