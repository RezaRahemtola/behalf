import { headline, ruleLines, type Labels } from '../lib/grantForm'
import type { Rules } from '../lib/rules'
import { cn } from '../lib/cn'

export function RuleList({ rules, approver, labels, className }: { rules: Rules; approver: string; labels: Labels; className?: string }) {
  return (
    <dl className={cn('grid grid-cols-[minmax(7rem,auto)_minmax(0,1fr)] gap-x-4', className)}>
      {ruleLines(rules, approver, labels).map((l) => (
        <div key={l.label} className="contents">
          <dt className="py-[7px] text-muted">{l.label}</dt>
          <dd className="min-w-0 py-[7px] text-fg">{l.value}</dd>
        </div>
      ))}
    </dl>
  )
}

export function Headline({ rules, approver, labels, className }: { rules: Rules; approver: string; labels: Labels; className?: string }) {
  return <p className={cn('text-balance', className)}>{headline(rules, approver, labels)}</p>
}

export function CanonicalRules({ rules, label = 'Raw rules' }: { rules: string; label?: string }) {
  return (
    <details className="group text-sm">
      <summary className="link w-fit cursor-pointer select-none">{label}</summary>
      <code className="mt-2 block rounded-md bg-sunk px-3 py-2 font-mono text-[12.5px] break-all">{rules}</code>
    </details>
  )
}
