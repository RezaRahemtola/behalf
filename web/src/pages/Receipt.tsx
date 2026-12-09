import { Link, useParams } from 'react-router'
import { useActivity, useLiveReload } from '../activity'
import { Address } from '../components/Copy'
import { EventIcon } from '../components/EventIcon'
import { Banner } from '../components/Tx'
import { Box, Button, PageHeader, Skeleton, StatusText } from '../components/ui'
import { ago, describe, txHex } from '../lib/activity'
import type { Hold, StreamEvent } from '../lib/api'
import { formatDateTime, payeeLabel, type Labels } from '../lib/grantForm'
import { holdLabel } from '../lib/grants'
import { toGnot } from '../lib/units'
import { useLoad } from '../lib/useLoad'
import { useNow } from '../lib/useNow'
import { useWallet } from '../wallet'

const TOKEN = /^[A-Za-z0-9_.:-]{1,64}$/
const stateTone = { held: 'amber', captured: 'green', voided: 'neutral', reclaimed: 'neutral' } as const

function stateWords(state: Hold['state'], hold: Hold | null, payee: string): string {
  switch (state) {
    case 'held':
      return hold ? `Held until ${formatDateTime(hold.deadline)}.` : 'Held.'
    case 'captured':
      return `Paid to ${payee}.`
    case 'voided':
      return 'Voided by the payee. Back in the grant.'
    case 'reclaimed':
      return 'Not captured by the deadline. Back in the grant.'
  }
  return ''
}

export function Receipt() {
  const { root = '', pid = '' } = useParams()
  const valid = /^[1-9]\d{0,19}$/.test(root) && TOKEN.test(pid)
  const key = root + '/' + pid
  return (
    <>
      <PageHeader title="Payment" />
      {valid ? <ReceiptBody hold={key} /> : <Banner tone="danger" title="Invalid payment id" />}
    </>
  )
}

function ReceiptBody({ hold: key }: { hold: string }) {
  const { api, address, cfg } = useWallet()
  const { events } = useActivity()
  const now = useNow(10000)
  const res = useLoad(key, async () => {
    const [hold, receipt] = await Promise.all([api.hold(key), api.receipt(key)])
    return { hold, receipt }
  })
  useLiveReload((e) => e.attrs.hold === key, res.reload)
  const labels: Labels = { me: address ?? '', agents: cfg?.agents }
  const trail = events.filter((e) => e.attrs.hold === key).reverse()
  const [root, pid] = key.split('/') as [string, string]
  const gnoweb = cfg ? cfg.gnoweb + '/r/' + cfg.escrow.replace(/^gno\.land\/r\//, '') + ':hold/' + key + '/receipt' : ''
  const raw = '/api/holds/' + encodeURIComponent(root) + '/' + encodeURIComponent(pid) + '/receipt'

  if (res.loading) {
    return (
      <Box className="flex flex-col gap-4 p-4" aria-busy="true" aria-label="Loading receipt">
        <Skeleton className="h-5 w-40" />
        <Skeleton className="h-10 w-48" />
        <Skeleton className="h-32 w-full" />
      </Box>
    )
  }
  if (!res.data) {
    return (
      <Banner tone="danger" title="Couldn’t read this payment." detail={String(res.error)}>
        <Button variant="secondary" className="mt-2" onClick={res.reload}>
          Try again
        </Button>
      </Banner>
    )
  }
  const { hold, receipt } = res.data
  const links = (
    <div className="flex flex-wrap gap-x-5 gap-y-2 border-t border-line pt-3 text-sm">
      <a href={raw} className="link" target="_blank" rel="noopener noreferrer">
        Raw JSON
      </a>
      {gnoweb && (
        <a href={gnoweb} className="link" target="_blank" rel="noopener noreferrer">
          View on gnoweb
        </a>
      )}
      <Link to={'/grants/' + root} className="link">
        Grant #{root}
      </Link>
    </div>
  )

  if (!hold && !receipt) {
    return (
      <Box className="flex flex-col gap-4 p-4">
        <div>
          <p className="font-medium">{trail.length > 0 ? 'Removed from chain state' : 'No record'}</p>
          <p className="text-13 text-muted">{key}</p>
        </div>
        <p className="text-muted">
          {trail.length > 0 ? 'Settled and removed after the retention period. History:' : 'Removed after settlement, or never existed.'}
        </p>
        {trail.length > 0 && <Trail events={trail} labels={labels} now={now} />}
        {links}
      </Box>
    )
  }

  const state = hold?.state ?? (receipt?.status as Hold['state'])
  const amount = hold?.amount ?? receipt!.amount
  const payee = hold?.payee ?? receipt!.payee
  return (
    <Box className="flex flex-col gap-4 p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <p className="text-13 text-muted">{key}</p>
          <p className="mt-1 text-3xl font-medium tracking-[-0.015em]">
            {toGnot(amount)}
            <span className="ml-1 text-xl font-normal">GNOT</span>
          </p>
          <p className="mt-1 flex flex-wrap items-center gap-1.5 text-muted">
            to{' '}
            {payee.startsWith('g1') && payeeLabel(payee, labels) !== 'you' ? (
              <Address value={payee} className="text-fg" />
            ) : (
              <span className="font-medium text-fg">{payeeLabel(payee, labels)}</span>
            )}
          </p>
        </div>
        {state && <StatusText tone={stateTone[state] ?? 'neutral'}>{holdLabel[state] ?? state}</StatusText>}
      </div>
      {state && stateWords(state, hold, payeeLabel(payee, labels)) && <p>{stateWords(state, hold, payeeLabel(payee, labels))}</p>}
      <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1.5 border-t border-line pt-3">
        <dt className="text-muted">Grant</dt>
        <dd>
          <Link to={'/grants/' + (hold?.grant ?? receipt!.grant)} className="link">
            #{hold?.grant ?? receipt!.grant}
          </Link>
        </dd>
        <dt className="text-muted">Payment id</dt>
        <dd className="break-all">{hold?.paymentId ?? receipt!.reference}</dd>
        {hold?.ref && (
          <>
            <dt className="text-muted">Reference</dt>
            <dd className="font-mono text-13 break-all">{hold.ref}</dd>
          </>
        )}
        <dt className="text-muted">Held at</dt>
        <dd>{formatDateTime(hold?.at ?? receipt!.iat)}</dd>
        {hold && (
          <>
            <dt className="text-muted">Deadline</dt>
            <dd>{formatDateTime(hold.deadline)}</dd>
          </>
        )}
      </dl>
      {trail.length > 0 && <Trail events={trail} labels={labels} now={now} />}
      {links}
    </Box>
  )
}

function Trail({ events, labels, now }: { events: StreamEvent[]; labels: Labels; now: number }) {
  return (
    <ol className="flex flex-col gap-3 border-t border-line pt-3">
      {events.map((e) => {
        const d = describe(e, labels)
        const hex = txHex(e.tx)
        return (
          <li key={e.id} className="flex items-center gap-3">
            <EventIcon kind={d.kind} tone={d.tone} />
            <div className="min-w-0 flex-1">
              <p className="font-medium">{d.title}</p>
              <p className="truncate font-mono text-xs text-muted" title={hex}>
                tx {hex.slice(0, 10)}…{hex.slice(-6)}
              </p>
            </div>
            <span className="text-13 text-muted">{e.time ? ago(e.time, now) : 'block ' + e.height}</span>
          </li>
        )
      })}
    </ol>
  )
}
