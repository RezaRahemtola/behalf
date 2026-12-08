import { useState } from 'react'
import { shortAddress } from '../lib/address'
import { cn } from '../lib/cn'

// Address shows a short address with a copy button.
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
    <span className={cn('inline-flex min-w-0 items-center gap-1.5', className)}>
      <span className={cn('font-mono text-sm', full && 'break-all')} title={value}>
        {full ? value : shortAddress(value)}
      </span>
      <button
        type="button"
        onClick={copy}
        className="cursor-pointer rounded p-1 text-muted hover:bg-surface-2 hover:text-fg"
        aria-label={copied ? 'Copied' : 'Copy ' + value}
      >
        {copied ? (
          <svg viewBox="0 0 16 16" className="size-3.5 text-ok" aria-hidden>
            <path d="M3 8.5l3 3 7-7" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        ) : (
          <svg viewBox="0 0 16 16" className="size-3.5" aria-hidden>
            <rect x="5" y="5" width="8.5" height="8.5" rx="1.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
            <path d="M10.5 3.5V3A1.5 1.5 0 0 0 9 1.5H3A1.5 1.5 0 0 0 1.5 3v6A1.5 1.5 0 0 0 3 10.5h.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
          </svg>
        )}
      </button>
    </span>
  )
}
