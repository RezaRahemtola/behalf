import type { ReactNode } from 'react'
import { shortAddress } from '../lib/address'
import { knownName, realmShort, realmUrl, type Labels } from '../lib/grantForm'
import { useWallet } from '../wallet'
import { Avatar } from './Avatar'

// Realm shows a realm path short, linked to gnoweb when there is one.
export function Realm({ path, className }: { path: string; className?: string }) {
  const { cfg } = useWallet()
  const url = realmUrl(path, cfg?.gnoweb)
  const text = realmShort(path, cfg?.namespace)
  return url ? (
    <a href={url} className={'link ' + (className ?? '')} target="_blank" rel="noopener noreferrer" title={path}>
      {text}
    </a>
  ) : (
    <span className={className} title={path}>
      {text}
    </span>
  )
}

// payeeTitle is a payee's first line: its name, else whether the grant
// allows it. allowed undefined means the allowlist is not known here.
export function payeeTitle(p: string, labels: Labels, allowed?: string[]): string {
  const name = knownName(p, labels)
  if (name) return name
  if (p === labels.me) return 'You'
  if (!allowed) return 'Address'
  return allowed.includes(p) ? 'Allowed payee' : 'Unknown address'
}

// Payee is an avatar, the payee's name and its address or realm below.
export function Payee({ p, labels, allowed, tag, className }: { p: string; labels: Labels; allowed?: string[]; tag?: ReactNode; className?: string }) {
  const name = knownName(p, labels)
  return (
    <div className={'flex min-w-0 items-center gap-2.5 ' + (className ?? '')}>
      <Avatar name={name} address={p} />
      <span className="flex min-w-0 flex-col leading-5">
        <span className="flex flex-wrap items-center gap-2 font-medium">
          {payeeTitle(p, labels, allowed)}
          {tag}
        </span>
        <span className="truncate text-13 text-muted" title={p}>
          {p.startsWith('gno.land/') ? <Realm path={p} /> : shortAddress(p)}
        </span>
      </span>
    </div>
  )
}
