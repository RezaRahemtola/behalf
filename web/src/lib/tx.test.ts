import { describe, expect, it, vi } from 'vitest'
import type { SignedTx } from './adena'
import { createApi } from './api'
import { always, expectGrant, expectHold, expectTask, isRefusal, submitAndVerify, taskPending, txValueFrom } from './tx'

const tx = (value?: string, hash = 'h'): SignedTx => ({ hash, height: 1, gasUsed: 1, value, raw: {} })

function jsonFetch(routes: Record<string, [number, unknown] | Array<[number, unknown]>>) {
  const seen: Record<string, number> = {}
  return vi.fn(async (input: RequestInfo | URL) => {
    const k = String(input)
    let r = routes[k] ?? [500, { error: 'no route' }]
    if (Array.isArray(r[0])) {
      const list = r as Array<[number, unknown]>
      r = list[Math.min(seen[k] ?? 0, list.length - 1)]!
      seen[k] = (seen[k] ?? 0) + 1
    }
    const [status, body] = r as [number, unknown]
    return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
  }) as unknown as typeof fetch
}

const FUTURE = 4102444800
const task = (state: string, message = '', deadline = FUTURE) => ({
  id: '1.p.1', contextId: '1', status: { state, message, timestamp: '' }, metadata: { gno: { deadline } },
})

describe('submitAndVerify', () => {
  it('refuses an already approved task without sending, even when the tx value would be undefined', async () => {
    const api = createApi(jsonFetch({ '/api/tasks/1.p.1': [200, task('TASK_STATE_COMPLETED')] }))
    const send = vi.fn(async () => tx(undefined))
    const out = await submitAndVerify({
      before: taskPending(api, '1.p.1'),
      send,
      after: expectTask(api, '1.p.1', 'TASK_STATE_COMPLETED'),
      returnsReason: true,
    })
    expect(out).toEqual({ status: 'refused', reason: 'already approved', tx: null })
    expect(send).not.toHaveBeenCalled()
  })

  it('reads the refusal from the node when the wallet hides it', async () => {
    // Pending before, approved after (by another tab): this tx itself refused.
    const api = createApi(
      jsonFetch({
        '/api/tasks/1.p.1': [
          [200, task('TASK_STATE_INPUT_REQUIRED')],
          [200, task('TASK_STATE_COMPLETED')],
        ],
        '/api/txs?hash=aGFzaA%3D%3D': [200, { hash: 'aGFzaA==', height: 3, failed: false, value: 'bad_state' }],
      }),
    )
    const out = await submitAndVerify({
      before: taskPending(api, '1.p.1'),
      send: async () => tx(undefined, 'aGFzaA=='),
      after: expectTask(api, '1.p.1', 'TASK_STATE_COMPLETED'),
      returnsReason: true,
      txValue: txValueFrom(api),
    })
    expect(out).toMatchObject({ status: 'refused', reason: 'bad_state' })
  })

  it('never reports a returned refusal as success', async () => {
    const after = vi.fn(always)
    const out = await submitAndVerify({ before: always, send: async () => tx('expired'), after, returnsReason: true })
    expect(out).toMatchObject({ status: 'refused', reason: 'expired' })
    expect(after).not.toHaveBeenCalled()
  })

  it('requires the transition after an ok tx', async () => {
    expect(
      await submitAndVerify({ before: always, send: async () => tx('ok'), after: async () => ({ ok: false, reason: 'expired' }), returnsReason: true }),
    ).toMatchObject({ status: 'refused', reason: 'expired' })
    expect(await submitAndVerify({ before: always, send: async () => tx(undefined), after: always })).toMatchObject({ status: 'ok' })
  })

  it('treats failed reads as unverified, not success', async () => {
    const boom = async (): Promise<never> => {
      throw new Error('bridge down')
    }
    expect(await submitAndVerify({ before: boom, send: async () => tx(), after: always })).toEqual({
      status: 'refused', reason: 'unverified: bridge down', tx: null,
    })
    expect(await submitAndVerify({ before: always, send: async () => tx(), after: boom })).toMatchObject({
      status: 'refused', reason: 'unverified: bridge down',
    })
    const out = await submitAndVerify({ before: always, send: async () => tx(undefined), after: async () => ({ ok: false, reason: 'state is held' }), returnsReason: true, txValue: boom })
    expect(out).toMatchObject({ status: 'refused', reason: 'state is held' })
  })

  it('propagates wallet errors', async () => {
    await expect(submitAndVerify({ before: always, send: async () => Promise.reject(new Error('declined')), after: always })).rejects.toThrow('declined')
  })

  it('classifies reason strings', () => {
    expect(isRefusal('ok')).toBe(false)
    expect(isRefusal('ok:3/p')).toBe(false)
    for (const r of ['expired', 'bad_state', 'unauthorized', 'not_found', 'okay']) expect(isRefusal(r)).toBe(true)
  })
})

describe('verifiers', () => {
  it('checks the task before and after Approve', async () => {
    const api = createApi(
      jsonFetch({
        '/api/tasks/1.p.1': [200, task('TASK_STATE_COMPLETED')],
        '/api/tasks/1.p.2': [200, task('TASK_STATE_CANCELED', 'expired')],
        '/api/tasks/1.p.3': [404, { gone: true }],
        '/api/tasks/1.p.4': [200, task('TASK_STATE_INPUT_REQUIRED', '', 100)],
        '/api/tasks/1.p.5': [200, task('TASK_STATE_INPUT_REQUIRED')],
      }),
    )
    expect(await expectTask(api, '1.p.1', 'TASK_STATE_COMPLETED')()).toEqual({ ok: true })
    expect(await expectTask(api, '1.p.2', 'TASK_STATE_COMPLETED')()).toEqual({ ok: false, reason: 'expired' })
    expect(await expectTask(api, '1.p.1', 'TASK_STATE_REJECTED')()).toEqual({ ok: false, reason: 'already approved' })
    expect(await expectTask(api, '1.p.3', 'TASK_STATE_REJECTED')()).toEqual({ ok: false, reason: 'not_found' })
    expect(await taskPending(api, '1.p.4', () => 200)()).toEqual({ ok: false, reason: 'expired' })
    expect(await taskPending(api, '1.p.5')()).toEqual({ ok: true })
    expect(await taskPending(api, '1.p.2')()).toEqual({ ok: false, reason: 'expired' })
  })

  it('reads holds and grants', async () => {
    const api = createApi(
      jsonFetch({
        '/api/holds/3/pay-1': [200, { id: '3/pay-1', state: 'held' }],
        '/api/grants/3': [200, { id: 3, deposit: 10, free: 4 }],
      }),
    )
    expect(await expectHold(api, '3/pay-1', 'held')()).toEqual({ ok: true })
    expect(await expectHold(api, '3/pay-1', 'reclaimed')()).toEqual({ ok: false, reason: 'state is held' })
    expect(await expectGrant(api, 3, (g) => (g.free === 4 ? null : 'free unchanged'))()).toEqual({ ok: true })
  })

  it('surfaces API errors', async () => {
    const api = createApi(jsonFetch({ '/api/grants/x': [400, { error: 'bad grant id' }] }))
    await expect(api.grant('x')).rejects.toMatchObject({ status: 400, message: 'bad grant id' })
  })
})
