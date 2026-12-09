import { cn } from '../lib/cn'
import type { Period } from '../lib/rules'
import { toGnot, toGnot2 } from '../lib/units'

export const periodLabel: Record<Period, string> = { hour: 'This hour', day: 'Today', week: 'This week' }

// Bar is a budget line: "0.10 of 5 GNOT spent" over a bar filled by what is spent (ugnot).
export function Bar({ label, used, limit, verb = 'spent', className }: { label: string; used: bigint; limit: bigint; verb?: string; className?: string }) {
  return (
    <div className={cn('grid grid-cols-[1fr_auto] gap-y-1.5', className)}>
      <span>{label}</span>
      <span className="text-sm text-muted">
        <span className="font-medium text-fg">{used > 0n ? toGnot2(used) : '0'}</span> of {toGnot(limit)} GNOT {verb}
      </span>
      <progress
        className="bar col-span-2"
        max={limit > 0n ? 1000 : 1}
        value={limit > 0n ? Number(((used > limit ? limit : used) * 1000n) / limit) : 0}
        aria-label={`${label}: ${toGnot(used)} of ${toGnot(limit)} GNOT`}
      />
    </div>
  )
}
