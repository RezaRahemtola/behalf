import type { ReactNode } from 'react'
import { Avatar } from './Avatar'
import { Logo } from './Logo'
import { Count, Icon, Tag } from './ui'

// ProductShot is a static grant page drawn with the app's own components
// and sample data, for the landing page. It is inert: nothing in it acts.

const nav: Array<[string, 'grants' | 'approvals' | 'activity' | 'keys' | 'agents', ReactNode?]> = [
  ['Grants', 'grants', <span className="ml-auto text-13 text-muted">3</span>],
  ['Approvals', 'approvals', <span className="ml-auto inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-warn-fill px-[5px] text-xs font-semibold text-warn shadow-[inset_0_0_0_1px_var(--amber-line)]">1</span>],
  ['Activity', 'activity'],
  ['Keys', 'keys'],
  ['Agents', 'agents'],
]

const rows: Array<{ name: string; sub: string; tag?: ReactNode; id: string; status: ReactNode; block: string; amount: string; struck?: boolean; blockie?: string }> = [
  { name: 'dataseller', sub: 'g1vcr0mp…trx7', tag: <Tag tone="amber">Needs approval</Tag>, id: 'dataset-1', status: 'Waiting for you', block: '14209', amount: '2.50' },
  { name: 'inference', sub: 'r/behalf/inference', id: 'infer-1', status: <span className="font-medium text-ok">Paid</span>, block: '14201', amount: '0.10' },
  {
    name: 'Unknown address',
    sub: 'g1u7y667…w9zq',
    tag: <Tag tone="red">Blocked</Tag>,
    id: 'inj-1',
    status: <span className="text-danger">payee not allowed</span>,
    block: '14188',
    amount: '1.00',
    struck: true,
    blockie: 'g1u7y667z64x2h7vc6fmpcprgey4ck233jaww9zq',
  },
]

function Line({ label, used, limit }: { label: string; used: string; limit: string }) {
  const pct = (Number(used) / Number(limit)) * 100
  return (
    <div className="grid grid-cols-[1fr_auto] gap-y-1.5 text-sm">
      <span>{label}</span>
      <span className="text-muted">
        <span className="font-medium text-fg">{used}</span> of {limit} GNOT spent
      </span>
      <div className="col-span-2 h-1 overflow-hidden rounded-full bg-fill-2">
        <div className={pct < 3 ? 'h-full w-[3%] bg-accent' : 'h-full w-[4%] bg-accent'} />
      </div>
    </div>
  )
}

export function ProductShot() {
  return (
    <div
      inert
      role="img"
      aria-label="A grant in Behalf: a payment waiting for approval, the grant's balance and its payments"
      className="overflow-hidden rounded-xl border border-border bg-bg shadow-[0_24px_64px_-24px_rgba(30,34,60,0.25)]"
    >
      <div className="flex lg:grid lg:grid-cols-[200px_minmax(0,1fr)]">
        <div className="hidden flex-col gap-0.5 border-r border-line bg-side px-2.5 py-3 lg:flex">
          <span className="px-2 pt-1 pb-3">
            <Logo />
          </span>
          <span className="mb-3 flex items-center gap-2 rounded-md border border-border bg-surface px-2 py-1.5 text-sm">
            <Avatar address="g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5" size={20} />
            <span className="flex flex-col leading-4">
              <span className="font-medium">g1jg8mtu…sqf5</span>
              <span className="text-xs text-muted">Adena · test11</span>
            </span>
          </span>
          {nav.map(([label, icon, extra], i) => (
            <span key={label} className={'flex h-8 items-center gap-2.5 rounded-md px-2 text-sm ' + (i === 0 ? 'bg-accent-fill font-medium text-accent' : '')}>
              <Icon name={icon} className={i === 0 ? 'text-accent' : 'text-muted'} />
              {label}
              {extra}
            </span>
          ))}
        </div>

        <div className="flex min-w-0 flex-1 flex-col gap-5 p-4 md:p-7">
          <div className="flex flex-wrap items-start gap-3">
            <div className="min-w-0">
              <p className="text-13 text-muted">
                <span className="text-accent">Grants</span> › #7
              </p>
              <p className="text-xl font-medium md:text-2xl">
                Grant #7 <span className="font-normal text-muted">Demo agent</span>
              </p>
              <p className="text-13 text-muted">
                Ends Jan 8, 2027 · <span className="text-accent">r/behalf/escrow</span>
              </p>
            </div>
            <div className="ml-auto hidden gap-2 sm:flex">
              <span className="inline-flex h-[34px] items-center gap-1.5 rounded-md border border-border px-3.5 text-sm font-medium">
                Withdraw <Count>4.90</Count>
              </span>
              <span className="inline-flex h-[34px] items-center rounded-md border border-border px-3.5 text-sm font-medium">Sub-grant</span>
            </div>
          </div>

          <div className="flex flex-col gap-3 rounded-md border border-warn-line bg-warn-fill px-4 py-3 text-sm md:flex-row md:items-center">
            <span className="hidden text-warn md:flex">
              <Icon name="clock" />
            </span>
            <p className="min-w-0 flex-1">
              Demo agent wants to pay <b className="font-semibold">2.50 GNOT</b> to dataseller. Over your 2 GNOT approval threshold.
            </p>
            <div className="flex items-center gap-2">
              <span className="mr-1 whitespace-nowrap text-warn">in 58 min</span>
              <span className="inline-flex h-[34px] items-center rounded-md border border-border bg-surface px-3.5 font-medium">Reject</span>
              <span className="inline-flex h-[34px] items-center rounded-md bg-accent px-3.5 font-medium text-accent-fg">Review</span>
            </div>
          </div>

          <div className="grid gap-5 lg:grid-cols-[auto_minmax(0,1fr)] lg:gap-12">
            <dl className="grid grid-cols-2 items-baseline gap-x-6 gap-y-2 sm:grid-cols-4">
              {[
                ['Free', '4.90'],
                ['Deposit', '5.00'],
                ['Paid', '0.10'],
                ['Held', '0'],
              ].map(([label, v], i) => (
                <div key={label} className="flex flex-col">
                  <dt className="text-13 text-muted">{label}</dt>
                  <dd className={i === 0 ? 'text-2xl font-medium whitespace-nowrap' : 'text-lg font-medium'}>
                    {v}
                    {i === 0 && <span className="ml-1 text-base font-normal text-muted">GNOT</span>}
                  </dd>
                </div>
              ))}
            </dl>
            <div className="flex flex-col gap-3">
              <Line label="Budget" used="0.10" limit="5.00" />
              <Line label="Today" used="0.10" limit="3.00" />
            </div>
          </div>

          <div className="overflow-hidden rounded-md border border-border">
            <div className="grid grid-cols-[minmax(0,1fr)_auto] border-b border-line px-4 py-2.5 text-13 text-muted sm:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_4.5rem_4rem]">
              <span>Payee</span>
              <span className="hidden sm:block">Payment</span>
              <span className="hidden sm:block">Block</span>
              <span className="text-right">GNOT</span>
            </div>
            {rows.map((r) => (
              <div
                key={r.id}
                className="grid grid-cols-[minmax(0,1fr)_auto] items-center border-b border-line px-4 py-3 last:border-0 sm:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_4.5rem_4rem]"
              >
                <span className="flex min-w-0 items-center gap-2.5">
                  <Avatar name={r.blockie ? undefined : r.name} address={r.blockie} />
                  <span className="flex min-w-0 flex-col leading-5">
                    <span className="flex flex-wrap items-center gap-2 text-sm font-medium">
                      {r.name}
                      {r.tag}
                    </span>
                    <span className={'truncate text-13 ' + (r.sub.startsWith('r/') ? 'text-accent' : 'text-muted')}>{r.sub}</span>
                  </span>
                </span>
                <span className="hidden flex-col text-sm leading-5 sm:flex">
                  <span className={r.id.startsWith('infer') ? 'text-accent' : ''}>{r.id}</span>
                  <span className="text-13 text-muted">{r.status}</span>
                </span>
                <span className="hidden text-sm text-muted sm:block">{r.block}</span>
                <span className={'text-right text-sm ' + (r.struck ? 'text-muted line-through' : 'font-medium')}>{r.amount}</span>
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  )
}
