import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { SignedTx } from '../lib/adena'
import { cn } from '../lib/cn'
import { explain, reasonMessage } from '../lib/errors'
import type { Action, Ctx } from '../lib/owner'
import { useWallet } from '../wallet'
import { Button, Spinner } from './ui'

export type TxState =
  | { phase: 'idle' }
  | { phase: 'sign' }
  | { phase: 'confirm' }
  | { phase: 'ok'; tx: SignedTx; id?: string }
  | { phase: 'refused'; reason: string; sent: boolean; id?: string }
  | { phase: 'error'; title: string; detail: string; error: unknown }

export const busy = (s: TxState) => s.phase === 'sign' || s.phase === 'confirm'

// useTx runs owner actions with the connected account and tracks their
// phase: Adena popup, then the post-tx chain read.
// signer pins the account the actions sign as (default: the connected one).
export function useTx(signer?: string) {
  const { ctx: current } = useWallet()
  const ctx = useMemo(() => (current && signer ? { ...current, me: signer } : current), [current, signer])
  const [state, setState] = useState<TxState>({ phase: 'idle' })
  const live = useRef(true)
  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
    }
  }, [])
  const set = useCallback((s: TxState) => live.current && setState(s), [])

  const tracked = useMemo<Ctx | null>(() => {
    if (!ctx) return null
    return {
      ...ctx,
      wallet: {
        sign: async (msgs, opts) => {
          set({ phase: 'sign' })
          const tx = await ctx.wallet.sign(msgs, opts)
          set({ phase: 'confirm' })
          return tx
        },
      },
    }
  }, [ctx, set])

  const run = useCallback(
    async (make: (c: Ctx) => Action): Promise<TxState> => {
      if (!tracked) {
        const s: TxState = { phase: 'error', title: 'Connect Adena first.', detail: '', error: null }
        set(s)
        return s
      }
      let s: TxState
      try {
        set({ phase: 'sign' })
        const out = await make(tracked).run()
        s = out.status === 'ok' ? { phase: 'ok', tx: out.tx, id: out.id } : { phase: 'refused', reason: out.reason, sent: out.tx !== null, id: out.id }
      } catch (e) {
        const x = explain(e)
        s = { phase: 'error', title: x.title, detail: x.detail, error: e }
      }
      set(s)
      return s
    },
    [tracked, set],
  )

  const reset = useCallback(() => set({ phase: 'idle' }), [set])
  return { state, run, reset, ctx: tracked }
}

type Tone = 'ok' | 'danger' | 'warn' | 'info'

const toneClass: Record<Tone, string> = {
  ok: 'border-ok-line bg-ok-fill',
  danger: 'border-danger-line bg-danger-fill',
  warn: 'border-warn-line bg-warn-fill',
  info: 'border-border bg-sunk',
}

const titleClass: Record<Tone, string> = { ok: 'text-ok', danger: 'text-danger', warn: 'text-warn', info: 'text-fg' }

export function Banner({ tone, title, children, detail }: { tone: Tone; title: ReactNode; children?: ReactNode; detail?: string }) {
  return (
    <div role={tone === 'danger' || tone === 'warn' ? 'alert' : 'status'} className={cn('rounded-md border px-4 py-3 text-sm', toneClass[tone])}>
      <p className={cn('font-medium', titleClass[tone])}>{title}</p>
      {children && <div className="mt-0.5 text-fg">{children}</div>}
      {detail && (
        <details className="mt-2 text-13 text-muted">
          <summary className="cursor-pointer select-none">Details</summary>
          <pre className="mt-2 max-h-48 overflow-auto rounded-md border border-line bg-surface p-2 font-mono text-xs break-all whitespace-pre-wrap">{detail}</pre>
        </details>
      )}
    </div>
  )
}

// withBlock appends the block a confirmed tx landed in, as proof.
function withBlock(title: ReactNode, height: number): ReactNode {
  return typeof title === 'string' && height > 0 ? `${title} · block ${height}` : title
}

// TxStatus shows the phase of a running action and its verified outcome.
export function TxStatus({ state, success }: { state: TxState; success?: ReactNode }) {
  switch (state.phase) {
    case 'idle':
      return null
    case 'sign':
      return (
        <Banner tone="info" title={<span className="inline-flex items-center gap-2"><Spinner /> Confirm in Adena…</span>} />
      )
    case 'confirm':
      return (
        <Banner tone="info" title={<span className="inline-flex items-center gap-2"><Spinner /> Confirming on chain…</span>} />
      )
    case 'ok':
      return <Banner tone="ok" title={withBlock(success ?? 'Confirmed on chain', state.tx.height)} />
    case 'refused':
      return (
        <Banner tone="danger" title={state.sent ? 'Refused on chain' : 'Not sent'} detail={state.reason}>
          {reasonMessage(state.reason)}
        </Banner>
      )
    case 'error':
      return <Banner tone="danger" title={state.title} detail={state.detail} />
  }
}

export function SignButton({ state, children, ...props }: Parameters<typeof Button>[0] & { state: TxState }) {
  return (
    <Button {...props} disabled={props.disabled || busy(state)}>
      {busy(state) && <Spinner />}
      {children}
    </Button>
  )
}
