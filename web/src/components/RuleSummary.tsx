import type { ReactNode } from 'react'
import { headline, payeeLabel, ruleLines, type Labels } from '../lib/grantForm'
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

// Headline is the rule sentence; with href, payee names that have one are links.
export function Headline({
  rules,
  approver,
  labels,
  className,
  href,
}: {
  rules: Rules
  approver: string
  labels: Labels
  className?: string
  href?: (payee: string) => string | undefined
}) {
  let parts: ReactNode[] = [headline(rules, approver, labels)]
  for (const p of href ? rules.payees : []) {
    const url = href!(p)
    const name = payeeLabel(p, labels)
    if (!url) continue
    parts = parts.flatMap((x, i) => {
      if (typeof x !== 'string' || !x.includes(name)) return [x]
      const [before, ...rest] = x.split(name)
      return [
        before,
        <a key={p + i} href={url} className="link" target="_blank" rel="noopener noreferrer">
          {name}
        </a>,
        rest.join(name),
      ]
    })
  }
  return <p className={cn('text-pretty', className)}>{parts}</p>
}

export function CanonicalRules({ rules, label = 'Raw rules' }: { rules: string; label?: string }) {
  return (
    <details className="group text-sm">
      <summary className="link w-fit cursor-pointer select-none">{label}</summary>
      <code className="mt-2 block rounded-md bg-sunk px-3 py-2 font-mono text-[12.5px] break-all">{rules}</code>
    </details>
  )
}
