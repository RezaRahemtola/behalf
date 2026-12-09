import { describe, expect, it, vi } from 'vitest'
import { ago, deniedReason, describe as describeEvent, groupByGrant, txHex } from './activity'
import { formatShort, inTime } from './grantForm'
import type { StreamEvent } from './api'
import { compareIds, openEventStream, type EventSourceCtor } from './events'

// FakeSource is a scripted EventSource.
class FakeSource {
  static all: FakeSource[] = []
  readyState = 0
  onmessage: ((m: MessageEvent<string>) => void) | null = null
  onerror: (() => void) | null = null
  listeners: Record<string, Array<() => void>> = {}
  closed = false
  constructor(public url: string) {
    FakeSource.all.push(this)
  }
  addEventListener(t: string, fn: () => void) {
    ;(this.listeners[t] ??= []).push(fn)
  }
  close() {
    this.closed = true
    this.readyState = 2
  }
  send(e: Partial<StreamEvent> & { id: string }) {
    this.onmessage?.({ data: JSON.stringify({ type: 'HoldCaptured', height: 1, tx: '', attrs: {}, ...e }) } as MessageEvent<string>)
  }
  emit(t: string) {
    for (const fn of this.listeners[t] ?? []) fn()
  }
  fail(closed: boolean) {
    this.readyState = closed ? 2 : 0
    this.onerror?.()
  }
}

const OWNER = 'g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5'

describe('openEventStream', () => {
  it('marks the first backlog, drops repeats and resumes after a refused stream from the last id', () => {
    vi.useFakeTimers()
    FakeSource.all = []
    const got: Array<[string, boolean]> = []
    const statuses: string[] = []
    const stop = openEventStream(
      OWNER,
      { event: (e, b) => got.push([e.id, b]), reset: () => got.push(['reset', false]), status: (s) => statuses.push(s) },
      { Source: FakeSource as unknown as EventSourceCtor, delays: [100] },
    )
    const s1 = FakeSource.all[0]!
    expect(s1.url).toBe('/api/events?address=' + OWNER)
    s1.send({ id: '5:0:1' })
    s1.send({ id: '7:2:0' })
    s1.emit('ready')
    s1.send({ id: '7:2:0' })
    s1.send({ id: '9:0:0' })
    s1.fail(true)
    expect(statuses).toEqual(['connecting', 'live', 'reconnecting'])
    vi.advanceTimersByTime(100)
    const s2 = FakeSource.all[1]!
    expect(s2.url).toBe('/api/events?address=' + OWNER + '&after=9%3A0%3A0')
    s2.send({ id: '9:0:0' })
    s2.send({ id: '10:0:0' })
    s2.emit('reset')
    expect(got).toEqual([
      ['5:0:1', true],
      ['7:2:0', true],
      ['9:0:0', false],
      ['10:0:0', false],
      ['reset', false],
    ])
    stop()
    expect(s2.closed).toBe(true)
    vi.useRealTimers()
  })

  it('leaves a dropped connection to the EventSource’s own retry', () => {
    FakeSource.all = []
    const statuses: string[] = []
    openEventStream(OWNER, { event: () => {}, reset: () => {}, status: (s) => statuses.push(s) }, { Source: FakeSource as unknown as EventSourceCtor })
    FakeSource.all[0]!.fail(false)
    expect(FakeSource.all).toHaveLength(1)
    expect(statuses).toEqual(['connecting', 'reconnecting'])
  })

  it('orders ids by chain position', () => {
    expect(['10:0:0', '9:1:0', '9:0:12', '9:0:2'].sort(compareIds)).toEqual(['9:0:2', '9:0:12', '9:1:0', '10:0:0'])
  })
})

const ev = (id: string, type: string, attrs: Record<string, string>): StreamEvent => ({ id, type, height: 1, tx: '', attrs })

describe('activity words', () => {
  const l = { me: OWNER, agents: [{ name: 'inference', realm: 'gno.land/r/x/agents/inference/v0' }] }
  it('says why a payment was blocked', () => {
    expect(deniedReason('payee_not_allowed')).toBe('Blocked · payee not allowed')
    expect(deniedReason('budget_exceeded')).toBe('Blocked · over budget')
    expect(deniedReason('something_new')).toBe('Blocked · something new')
    const d = describeEvent(ev('1:0:0', 'Denied', { grant: '3', reason: 'payee_not_allowed', amount: '1000000', payee: OWNER, paymentId: 'inj-1' }), l)
    expect(d).toMatchObject({ kind: 'blocked', tone: 'danger', title: 'Blocked · payee not allowed', detail: '1.00 GNOT to you · Payment inj-1', grant: '3' })
  })

  it('describes payments, approvals and grants', () => {
    expect(describeEvent(ev('1:0:0', 'HoldCaptured', { hold: '3/p', grant: '3', amount: '1500000', payee: 'gno.land/r/x/agents/inference/v0' }), l)).toMatchObject({
      title: 'Paid 1.50 GNOT to inference',
      link: '/holds/3/p',
    })
    expect(describeEvent(ev('1:0:0', 'ApprovalRequested', { task: '3.big.1', grant: '5', amount: '2500000', payee: OWNER }), l)).toMatchObject({
      kind: 'ask',
      title: 'Approval request · 2.50 GNOT to you',
      link: '/approvals/3.big.1',
      grant: '5',
    })
    expect(describeEvent(ev('1:0:0', 'Revoked', { id: '9' }), l)).toMatchObject({ title: 'Grant #9 revoked', grant: '9' })
  })

  it('groups by grant, newest group first', () => {
    const g = groupByGrant([ev('9:0:0', 'Revoked', { id: '5' }), ev('8:0:0', 'HoldCaptured', { grant: '3' }), ev('7:0:0', 'Withdrawn', { id: '5' })])
    expect(g.map((x) => [x.grant, x.events.map((e) => e.id)])).toEqual([
      ['5', ['9:0:0', '7:0:0']],
      ['3', ['8:0:0']],
    ])
  })

  it('counts down and formats times', () => {
    expect(inTime(1000, 1000)).toBeNull()
    expect(inTime(1045, 1000)).toBe('in 45 s')
    expect(inTime(1000 + 272, 1000)).toBe('in 4 min')
    expect(inTime(1000 + 7260, 1000)).toBe('in 2 h 1 min')
    expect(formatShort(new Date(2026, 11, 9, 19, 7).getTime() / 1000)).toBe('Dec 9, 19:07')
    expect(ago(100, 105)).toBe('just now')
    expect(ago(100, 400)).toBe('5 min ago')
    expect(txHex('3q2+7w==')).toBe('deadbeef')
  })
})
