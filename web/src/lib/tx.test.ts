import { describe, expect, it, vi } from 'vitest'
import type { SignedTx } from './adena'
import { createApi } from './api'
import { expectGrant, expectHold, expectTask, isRefusal, submitAndVerify } from './tx'

const tx = (value?: string): SignedTx => ({ hash: 'h', height: 1, gasUsed: 1, value, raw: {} })

function jsonFetch(routes: Record<string, [number, unknown]>) {
  return vi.fn(async (input: RequestInfo | URL) => {
    const [status, body] = routes[String(input)] ?? [500, { error: 'no route' }]
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
  }) as unknown as typeof fetch
}

const task = (state: string, message = '') => ({ id: '1.p.1', contextId: '1', status: { state, message, timestamp: '' }, metadata: { gno: {} } })

describe('submitAndVerify', () => {
  it('never reports a returned refusal as success', async () => {
    const verify = vi.fn(async () => ({ ok: true as const }))
    const out = await submitAndVerify(async () => tx('expired'), verify, { returnsReason: true })
    expect(out).toMatchObject({ status: 'refused', reason: 'expired' })
    expect(verify).not.toHaveBeenCalled()
  })

  it('decides from the chain read when the tx says ok', async () => {
    expect(await submitAndVerify(async () => tx('ok'), async () => ({ ok: false, reason: 'expired' }), { returnsReason: true })).toMatchObject({
      status: 'refused',
      reason: 'expired',
    })
    expect(await submitAndVerify(async () => tx(undefined), async () => ({ ok: true }))).toMatchObject({ status: 'ok' })
  })

  it('treats a failed read as unverified, not success', async () => {
    const out = await submitAndVerify(async () => tx(undefined), async () => {
      throw new Error('bridge down')
    })
    expect(out).toMatchObject({ status: 'refused', reason: 'unverified: bridge down' })
  })

  it('propagates wallet errors', async () => {
    await expect(submitAndVerify(async () => Promise.reject(new Error('declined')), async () => ({ ok: true }))).rejects.toThrow('declined')
  })

  it('classifies reason strings', () => {
    expect(isRefusal('ok')).toBe(false)
    expect(isRefusal('ok:3/p')).toBe(false)
    for (const r of ['expired', 'bad_state', 'unauthorized', 'not_found', 'okay']) expect(isRefusal(r)).toBe(true)
  })
})

describe('verifiers', () => {
  it('reads the task state after Approve', async () => {
    const api = createApi(
      jsonFetch({
        '/api/tasks/1.p.1': [200, task('TASK_STATE_COMPLETED')],
        '/api/tasks/1.p.2': [200, task('TASK_STATE_CANCELED', 'expired')],
        '/api/tasks/1.p.3': [404, { gone: true }],
      }),
    )
    expect(await expectTask(api, '1.p.1', 'TASK_STATE_COMPLETED')()).toEqual({ ok: true })
    expect(await expectTask(api, '1.p.2', 'TASK_STATE_COMPLETED')()).toEqual({ ok: false, reason: 'expired' })
    expect(await expectTask(api, '1.p.1', 'TASK_STATE_REJECTED')()).toEqual({ ok: false, reason: 'already approved' })
    expect(await expectTask(api, '1.p.3', 'TASK_STATE_REJECTED')()).toEqual({ ok: false, reason: 'not_found' })
  })

  it('reads holds and grants', async () => {
    const api = createApi(
      jsonFetch({
        '/api/holds/3/pay-1': [200, { id: '3/pay-1', state: 'held' }],
        '/api/grants/3': [200, { id: 3, deposit: 10, free: 4 }],
      }),
    )
    expect(await expectHold(api, '3/pay-1', 'reclaimed')()).toEqual({ ok: false, reason: 'state is held' })
    expect(await expectGrant(api, 3, (g) => (g.free === 4 ? null : 'free unchanged'))()).toEqual({ ok: true })
  })

  it('surfaces API errors', async () => {
    const api = createApi(jsonFetch({ '/api/grants/x': [400, { error: 'bad grant id' }] }))
    await expect(api.grant('x')).rejects.toMatchObject({ status: 400, message: 'bad grant id' })
  })
})
