import type { Page } from '@playwright/test'

// Every DoContract the app sends, with what Adena returned: the report's gas
// table and the check of the success payload the app parses (src/lib/adena.ts).

export interface TxRecord {
  flow: string
  funcs: string[]
  gasWanted: number
  gasFee: number
  status: string
  type: string
  hash?: string
  height?: number
  gasUsed?: number
  data?: string
  error?: string
  keys?: string[]
  raw?: string
}

const MARK = '__behalf_tx__'

// Wraps window.adena.DoContract once Adena has injected it; the app reads
// window.adena on every call, so the wrapper sees each transaction.
const wrap = `(() => {
  const go = () => {
    const a = window.adena
    if (!a || a.__wrapped) return !!a
    const orig = a.DoContract.bind(a)
    a.DoContract = async (tx, opts) => {
      const r = await orig(tx, opts)
      const d = (r && r.data) || {}
      const dt = d.deliverTx || d.deliver_tx || {}
      const rb = dt.ResponseBase || dt.response_base || dt
      console.log('${MARK}' + JSON.stringify({
        funcs: tx.messages.map((m) => (m.value && m.value.func) || m.type),
        gasWanted: tx.gasWanted, gasFee: tx.gasFee, status: r.status, type: r.type,
        hash: d.hash, height: d.height, gasUsed: dt.GasUsed ?? dt.gas_used, data: rb.Data ?? rb.data,
        error: rb.Error ?? rb.error ?? (r.status === 'success' ? undefined : r.message), keys: Object.keys(d),
        raw: JSON.stringify(d).slice(0, 1500),
      }))
      return r
    }
    a.__wrapped = true
    return true
  }
  const t = setInterval(() => go() && clearInterval(t), 100)
})()`

export function recordTxs(page: Page, flow: () => string, out: TxRecord[]) {
  void page.addInitScript(wrap)
  page.on('console', (m) => {
    const t = m.text()
    if (!t.startsWith(MARK)) return
    let f = ''
    try {
      f = flow()
    } catch {
      // between tests
    }
    out.push({ flow: f, ...(JSON.parse(t.slice(MARK.length)) as Omit<TxRecord, 'flow'>) })
  })
}
