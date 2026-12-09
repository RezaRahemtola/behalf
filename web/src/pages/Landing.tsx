import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { Logo } from '../components/Logo'
import { ProductShot } from '../components/ProductShot'
import { Button, ButtonLink, buttonClass } from '../components/ui'
import { realmShort, realmUrl } from '../lib/grantForm'
import { toGnot2 } from '../lib/units'
import { useLoad } from '../lib/useLoad'
import { useWallet } from '../wallet'

const GITHUB = 'https://github.com/RezaRahemtola/behalf'

// The public page at /: its own top nav, no app sidebar.
export function Landing() {
  return (
    <div className="min-h-dvh bg-bg">
      <TopNav />
      <main>
        <Hero />
        <Numbers />
        <HowItWorks />
        <Enforced />
        <Standards />
        <SeeItRun />
      </main>
      <Footer />
    </div>
  )
}

const wrap = 'mx-auto w-full max-w-[1200px] px-4 md:px-8'

function Connect({ size = 'md' }: { size?: 'md' | 'lg' }) {
  const w = useWallet()
  if (w.address) {
    return (
      <ButtonLink to="/grants" size={size} variant={size === 'lg' ? 'secondary' : 'primary'}>
        Grants
      </ButtonLink>
    )
  }
  return (
    <Button size={size} variant={size === 'lg' ? 'secondary' : 'primary'} onClick={w.connect} disabled={!w.wallet || !w.installed || w.connecting}>
      {w.connecting ? 'Connecting…' : w.locked ? 'Unlock Adena' : 'Connect Adena'}
    </Button>
  )
}

function TopNav() {
  return (
    <header className="sticky top-0 z-20 border-b border-line bg-bg/95 backdrop-blur">
      <div className={wrap + ' flex h-14 items-center gap-6'}>
        <Link to="/" aria-label="Behalf home">
          <Logo />
        </Link>
        <nav aria-label="Site" className="flex items-center gap-5 text-sm text-muted">
          <Link to="/demo" className="hover:text-fg">
            Demo
          </Link>
          <Link to="/agents" className="hidden hover:text-fg sm:inline">
            Agents
          </Link>
          <a href={GITHUB} className="hidden hover:text-fg sm:inline" target="_blank" rel="noopener noreferrer">
            GitHub
          </a>
        </nav>
        <div className="ml-auto">
          <Connect />
        </div>
      </div>
    </header>
  )
}

function Hero() {
  const w = useWallet()
  return (
    <section className={wrap + ' pt-14 pb-12 md:pt-24'}>
      <h1 className="max-w-[16ch] text-[40px] leading-[1.05] font-medium tracking-[-0.025em] md:text-[64px]">Give your agent a warrant, not a wallet.</h1>
      <div className="mt-6 flex flex-col items-start gap-6">
        <p className="max-w-[46ch] text-lg leading-7 text-muted">
          You sign one grant on Gno.land. The agent pays only within its budget, caps and payees, and asks you above your threshold.
        </p>
        <div className="flex flex-wrap gap-2">
          <ButtonLink to="/demo" size="lg">
            Open the demo
          </ButtonLink>
          <Connect size="lg" />
        </div>
      </div>
      {w.connectError && <p className="mt-3 text-sm text-danger">{w.connectError}</p>}
      <div className="mt-12 md:mt-16">
        <ProductShot />
      </div>
    </section>
  )
}

// Numbers are the agents' on-chain record (r/agents) as this bridge lists it.
function Numbers() {
  const { api } = useWallet()
  const res = useLoad('landing-agents', () => api.agents())
  if (!res.data) return null
  const stats = [...res.data.agents.map((a) => a.stats), ...(res.data.bridgeAgents ?? []).map((a) => a.stats)].filter((s) => s !== null)
  const actions = stats.reduce((n, s) => n + s.actions, 0)
  if (actions === 0) return null
  const paid = stats.reduce((n, s) => n + BigInt(s.volume), 0n)
  const blocked = stats.reduce((n, s) => n + s.denied, 0)
  const items: Array<[string, string]> = [
    ['Services', String(res.data.agents.length)],
    ['Agent actions', String(actions)],
    ['Paid by agents', toGnot2(paid) + ' GNOT'],
    ['Blocked on chain', String(blocked)],
  ]
  return (
    <section className={wrap + ' pb-8'} aria-label="On chain now">
      <dl className="grid grid-cols-2 gap-x-6 gap-y-4 border-y border-line py-6 md:grid-cols-4">
        {items.map(([label, v]) => (
          <div key={label}>
            <dt className="text-sm text-muted">{label}</dt>
            <dd className="text-2xl font-medium">{v}</dd>
          </div>
        ))}
      </dl>
      <p className="mt-2 text-13 text-muted">Counted by r/agents on every Behalf payment.</p>
    </section>
  )
}

function Section({ title, lead, children }: { title: string; lead?: string; children: ReactNode }) {
  return (
    <section className={wrap}>
      <div className="grid gap-8 border-t border-line py-14 md:py-20 lg:grid-cols-[minmax(0,320px)_minmax(0,1fr)] lg:gap-16">
        <div>
          <h2 className="text-2xl font-medium tracking-[-0.01em]">{title}</h2>
          {lead && <p className="mt-2 text-muted">{lead}</p>}
        </div>
        <div className="min-w-0">{children}</div>
      </div>
    </section>
  )
}

function HowItWorks() {
  const steps: Array<[string, string]> = [
    ['Sign a grant', 'Budget, caps, payees, an approval threshold and an end date, in one Adena signature. The deposit sits in escrow.'],
    ['The agent pays within it', 'Each payment is a hold on the grant, captured when the service delivers. Anything outside the rules is blocked on chain.'],
    ['Above the threshold, it asks you', 'The payment waits as an approval request. Approve or reject in the app, or from a push notification.'],
  ]
  return (
    <Section title="How it works">
      <ol className="grid gap-8 md:grid-cols-3 md:gap-6">
        {steps.map(([t, d], i) => (
          <li key={t} className="flex flex-col gap-2 border-t border-border pt-4">
            <span className="text-13 font-medium text-accent">{i + 1}</span>
            <h3 className="text-lg font-semibold">{t}</h3>
            <p className="text-muted">{d}</p>
          </li>
        ))}
      </ol>
    </Section>
  )
}

function Enforced() {
  const rules: Array<[string, string]> = [
    ['Budget', 'Total the agent may spend over the grant’s life.'],
    ['Period cap', 'Most it may spend per hour, day or week.'],
    ['Max per payment', 'Largest single payment.'],
    ['Payee allowlist', 'Addresses and realms it may pay. Anyone else is blocked.'],
    ['Approval threshold', 'Above it, a payment waits for the approver.'],
    ['Expiry', 'The grant ends on its date. Session keys last 90 days at most.'],
    ['Sub-grants', 'An agent can pass part of its grant on, never more than it holds.'],
    ['Revoke', 'Stop the grant at any time. Unspent funds stay withdrawable.'],
  ]
  return (
    <Section title="What the realm enforces" lead="Checked by the escrow realm on every payment. An agent told otherwise, by a prompt or a page, still can’t pay.">
      <dl className="grid border-t border-line sm:grid-cols-2 sm:gap-x-10">
        {rules.map(([t, d]) => (
          <div key={t} className="flex flex-col gap-0.5 border-b border-line py-3.5">
            <dt className="font-medium">{t}</dt>
            <dd className="text-sm text-muted">{d}</dd>
          </div>
        ))}
      </dl>
    </Section>
  )
}

function Standards() {
  const items: Array<[string, string]> = [
    ['A2A v1.0.1', 'Passes every automated MUST test in a2a-tck (spec v1.0.1) on all declared transports.'],
    ['x402', 'An auth-capture scheme for Gno, built on gnolang/x402.'],
    ['MPP', 'A gno payment method for MPP, charge intent.'],
    ['AP2 v0.2', 'AP2 v0.2 mandates, enforced on-chain. Signatures verified off-chain.'],
    ['ERC-8004', 'ERC-8004 registration files served for each agent. Registration on Base Sepolia runs from a script.'],
  ]
  return (
    <Section title="Open standards" lead="Agents and services talk to Behalf through protocols they already speak.">
      <ul className="grid gap-px overflow-hidden rounded-md border border-border bg-line sm:grid-cols-2">
        {items.map(([t, d], i) => (
          <li key={t} className={'flex flex-col gap-1 bg-bg p-4' + (i === items.length - 1 && items.length % 2 === 1 ? ' sm:col-span-2' : '')}>
            <span className="font-medium">{t}</span>
            <span className="text-sm text-muted">{d}</span>
          </li>
        ))}
      </ul>
    </Section>
  )
}

function SeeItRun() {
  return (
    <section className={wrap + ' pb-14 md:pb-20'}>
      <div className="flex flex-col gap-6 rounded-xl border border-border bg-side p-6 md:flex-row md:items-center md:justify-between md:p-10">
        <div className="max-w-[52ch]">
          <h2 className="text-2xl font-medium tracking-[-0.01em]">See it run</h2>
          <p className="mt-2 text-muted">
            The demo agent hires an inference service, follows a prompt injection and buys a dataset over your threshold, all against one grant you sign.
          </p>
        </div>
        <ButtonLink to="/demo" size="lg">
          Open the demo
        </ButtonLink>
      </div>
    </section>
  )
}

function Footer() {
  const { cfg } = useWallet()
  const realms = cfg ? [cfg.escrow, cfg.agentsRealm].filter(Boolean) : []
  return (
    <footer className="border-t border-line">
      <div className={wrap + ' flex flex-col gap-6 py-10 text-sm text-muted md:flex-row md:items-start md:justify-between'}>
        <div className="flex flex-col gap-2">
          <Logo />
          <span>
            Built on{' '}
            <a href="https://gno.land" className="link" target="_blank" rel="noopener noreferrer">
              Gno.land
            </a>
          </span>
        </div>
        <ul className="flex flex-wrap gap-x-6 gap-y-2">
          <li>
            <a href={GITHUB} className={buttonClass('quiet', 'md', 'px-0 text-muted hover:bg-transparent hover:text-fg')} target="_blank" rel="noopener noreferrer">
              GitHub
            </a>
          </li>
          {realms.map((r) => {
            const url = realmUrl(r, cfg?.gnoweb)
            return (
              <li key={r}>
                {url ? (
                  <a href={url} className="link inline-flex h-[34px] items-center" target="_blank" rel="noopener noreferrer" title={r}>
                    {realmShort(r, cfg?.namespace)}
                  </a>
                ) : (
                  <span className="inline-flex h-[34px] items-center">{realmShort(r, cfg?.namespace)}</span>
                )}
              </li>
            )
          })}
        </ul>
      </div>
    </footer>
  )
}
