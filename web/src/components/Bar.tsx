import { cn } from '../lib/cn'
import { toGnot } from '../lib/units'

// Bar is a labelled <progress>: used vs limit in ugnot.
export function Bar({ label, used, limit, className }: { label: string; used: bigint; limit: bigint; className?: string }) {
  const pct = limit > 0n ? Number((used * 1000n) / limit) / 10 : 0
  const tone = pct >= 90 ? 'text-danger' : pct >= 70 ? 'text-warn' : 'text-accent'
  return (
    <div className={cn('flex flex-col gap-1.5', className)}>
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <span className="text-muted">{label}</span>
        <span className="tabular-nums">
          <span className="font-medium text-fg">{toGnot(used)}</span>
          <span className="text-muted"> / {toGnot(limit)} GNOT</span>
        </span>
      </div>
      <progress
        className={cn('bar', tone)}
        max={limit > 0n ? 1000 : 1}
        value={limit > 0n ? Number((used > limit ? limit : used) * 1000n / limit) : 0}
        aria-label={`${label}: ${toGnot(used)} of ${toGnot(limit)} GNOT`}
      />
    </div>
  )
}
