import { useState } from 'react'
import { shortAddress } from '../lib/address'
import { cn } from '../lib/cn'
import { Icon } from './ui'

// Address shows a short address in sans, or the full one in mono, with a copy button.
export function Address({ value, className, full }: { value: string; className?: string; full?: boolean }) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch {
      // clipboard unavailable
    }
  }
  return (
    <span className={cn('inline-flex min-w-0 items-center gap-1', className)}>
      <span className={cn(full ? 'font-mono text-13 break-all' : 'whitespace-nowrap')} title={value}>
        {full ? value : shortAddress(value)}
      </span>
      <button
        type="button"
        onClick={copy}
        className="cursor-pointer rounded-sm p-0.5 text-faint hover:text-fg"
        aria-label={copied ? 'Copied' : 'Copy ' + value}
      >
        <Icon name={copied ? 'check' : 'copy'} className={cn('size-3.5', copied && 'text-ok')} />
      </button>
    </span>
  )
}
