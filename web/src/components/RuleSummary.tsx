import { headline, ruleLines, type Labels } from '../lib/grantForm'
import type { Rules } from '../lib/rules'
import { cn } from '../lib/cn'

export function RuleList({ rules, approver, labels, className }: { rules: Rules; approver: string; labels: Labels; className?: string }) {
  return (
    <dl className={cn('divide-y divide-border text-sm', className)}>
      {ruleLines(rules, approver, labels).map((l) => (
        <div key={l.label} className="grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-4 py-2">
          <dt className="text-muted">{l.label}</dt>
          <dd className="text-right font-medium text-balance">{l.value}</dd>
        </div>
      ))}
    </dl>
  )
}

export function Headline({ rules, approver, labels, className }: { rules: Rules; approver: string; labels: Labels; className?: string }) {
  return <p className={cn('text-balance', className)}>{headline(rules, approver, labels)}</p>
}

export function CanonicalRules({ rules, label = 'Exact rules signed on chain' }: { rules: string; label?: string }) {
  return (
    <details className="group rounded-lg border border-border bg-bg text-sm">
      <summary className="cursor-pointer px-3 py-2 text-muted select-none hover:text-fg">{label}</summary>
      <code className="block border-t border-border px-3 py-2 font-mono text-xs break-all">{rules}</code>
    </details>
  )
}
