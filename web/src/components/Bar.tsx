import { cn } from '../lib/cn'
import type { Period } from '../lib/rules'
import { toGnot, toGnot2 } from '../lib/units'

export const periodLabel: Record<Period, string> = { hour: 'This hour', day: 'Today', week: 'This week' }

// Bar is a budget line: "0.10 of 5 GNOT spent" over a bar filled by what is spent (ugnot).
// bare drops the label line's left side, for a bar inside a labelled row.
export function Bar({ label, used, limit, verb = 'spent', bare, className }: { label: string; used: bigint; limit: bigint; verb?: string; bare?: boolean; className?: string }) {
  return (
    <div className={cn('grid grid-cols-[1fr_auto] gap-y-1.5', className)}>
      <span className={cn(bare && 'sr-only')}>{label}</span>
      <span className={cn('text-sm text-muted', bare && 'col-span-2')}>
        <span className="font-medium text-fg">{used > 0n ? toGnot2(used) : '0'}</span> of {toGnot2(limit)} GNOT {verb}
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
