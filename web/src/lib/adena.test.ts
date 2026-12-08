import { describe, expect, it, vi } from 'vitest'
import { createWallet, firstResult, WalletError, type AdenaApi, type AdenaResponse } from './adena'
import { mCall } from './msgs'

const OWNER = 'g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5'
const OTHER = 'g1ge87r9lhagxla7peluxj3t6gax4lttp2jgplf8'
const PKG = 'gno.land/r/' + OWNER + '/behalf/v0'

const ok = <T,>(type: string, data: T = {} as T): AdenaResponse<T> => ({ code: 0, status: 'success', type, message: '', data })
const fail = (type: string, data: unknown = {}, code = 4000): AdenaResponse => ({ code, status: 'failure', type, message: type, data })
const b64 = (s: string) => btoa(s)

function fakeAdena(over: Partial<AdenaApi> = {}) {
  let account = OWNER
  const listeners: Record<string, (v: unknown) => void> = {}
  const a = {
    AddEstablish: vi.fn(async () => ok('CONNECTION_SUCCESS')),
    GetAccount: vi.fn(async () => ok('GET_ACCOUNT', { address: account, chainId: 'mainnet' })),
    AddNetwork: vi.fn(async () => fail('NETWORK_ALREADY_EXISTS', {}, 4001)),
    SwitchNetwork: vi.fn(async () => fail('REDUNDANT_CHANGE_REQUEST', {}, 4000)),
    DoContract: vi.fn(async () =>
      ok('TRANSACTION_SUCCESS', {
        hash: 'aGFzaA==',
        height: '42',
        deliverTx: { ResponseBase: { Error: null, Data: b64('("ok" string)\n\n'), Log: '' }, GasWanted: '2000000', GasUsed: '1234567' },
      }),
    ),
    On: vi.fn((ev: string, cb: (v: unknown) => void) => {
      listeners[ev] = cb
    }),
    ...over,
  }
  return {
    a: a as unknown as AdenaApi & typeof a,
    setAccount: (x: string) => (account = x),
    emit: (ev: string, v: unknown) => listeners[ev]?.(v),
  }
}

const env = (a: AdenaApi | undefined) => ({
  chainId: 'dev',
  rpcUrl: 'http://127.0.0.1:26657',
  gas: { Approve: { wanted: 2000000, fee: 2000 }, CreateSession: { wanted: 1000000, fee: 1000 } },
  adena: () => a,
})

describe('wallet', () => {
  it('connects through establish, add and switch network', async () => {
    const f = fakeAdena()
    const w = createWallet(env(f.a))
    const acct = await w.connect()
    expect(acct.address).toBe(OWNER)
    expect(f.a.AddEstablish).toHaveBeenCalledWith('Behalf')
    expect(f.a.AddNetwork).toHaveBeenCalledWith({ chainId: 'dev', chainName: 'Behalf dev', rpcUrl: 'http://127.0.0.1:26657' })
    expect(f.a.SwitchNetwork).toHaveBeenCalledWith('dev')
  })

  it('maps a declined connection', async () => {
    const f = fakeAdena({ AddEstablish: vi.fn(async () => fail('CONNECTION_REJECTED')) })
    await expect(createWallet(env(f.a)).connect()).rejects.toMatchObject({ kind: 'rejected' })
  })

  it('reports a locked wallet', async () => {
    const f = fakeAdena({ GetAccount: vi.fn(async () => fail('WALLET_LOCKED', {}, 2000)) as unknown as AdenaApi['GetAccount'] })
    const w = createWallet(env(f.a))
    await expect(w.account()).rejects.toMatchObject({ kind: 'locked' })
    await expect(w.connect()).rejects.toMatchObject({ kind: 'locked' })
    await expect(w.sign([mCall(OWNER, PKG, 'Approve', [])], { signer: OWNER, gasKey: 'Approve' })).rejects.toMatchObject({ kind: 'locked' })
    expect(f.a.DoContract).not.toHaveBeenCalled()
  })

  it('reports a missing extension', async () => {
    const w = createWallet(env(undefined))
    expect(w.installed()).toBe(false)
    await expect(w.connect()).rejects.toMatchObject({ kind: 'missing' })
  })

  it('signs with networkInfo, gas and no result screen', async () => {
    const f = fakeAdena()
    const w = createWallet(env(f.a))
    const msg = mCall(OWNER, PKG, 'Approve', ['1.p.1'])
    const tx = await w.sign([msg], { signer: OWNER, gasKey: 'Approve' })
    expect(f.a.DoContract).toHaveBeenCalledWith(
      { messages: [msg], gasFee: 2000, gasWanted: 2000000, memo: '', networkInfo: { chainId: 'dev', rpcUrl: 'http://127.0.0.1:26657' } },
      { isVisibleResult: false },
    )
    expect(tx).toMatchObject({ hash: 'aGFzaA==', height: 42, gasUsed: 1234567, value: 'ok' })
  })

  it('adds up gas for multi-message txs', async () => {
    const f = fakeAdena()
    await createWallet(env(f.a)).sign([mCall(OWNER, PKG, 'Approve', [])], { signer: OWNER, gasKey: ['Approve', 'CreateSession'] })
    expect(vi.mocked(f.a.DoContract).mock.calls[0]![0]).toMatchObject({ gasFee: 3000, gasWanted: 3000000 })
  })

  it('refuses when Adena is on another account', async () => {
    const f = fakeAdena()
    f.setAccount(OTHER)
    const err = await createWallet(env(f.a))
      .sign([mCall(OWNER, PKG, 'Approve', [])], { signer: OWNER, gasKey: 'Approve' })
      .catch((e: unknown) => e)
    expect(err).toBeInstanceOf(WalletError)
    expect(err).toMatchObject({ kind: 'wrong_account', message: 'Switch Adena account to ' + OWNER })
    expect(f.a.DoContract).not.toHaveBeenCalled()
  })

  it('refuses messages naming another signer', async () => {
    const f = fakeAdena()
    await expect(createWallet(env(f.a)).sign([mCall(OTHER, PKG, 'Approve', [])], { signer: OWNER, gasKey: 'Approve' })).rejects.toThrow()
    expect(f.a.DoContract).not.toHaveBeenCalled()
  })

  it('maps rejected and failed txs', async () => {
    const rejected = fakeAdena({ DoContract: vi.fn(async () => fail('TRANSACTION_REJECTED')) })
    await expect(createWallet(env(rejected.a)).sign([mCall(OWNER, PKG, 'Approve', [])], { signer: OWNER, gasKey: 'Approve' })).rejects.toMatchObject({ kind: 'rejected' })

    const failed = fakeAdena({
      DoContract: vi.fn(async () =>
        fail('TRANSACTION_FAILED', { hash: 'h', deliverTx: { ResponseBase: { Error: { '@type': '/vm.VMError' }, Log: 'behalf: amount exceeds free funds' } } }, 4001),
      ),
    })
    await expect(createWallet(env(failed.a)).sign([mCall(OWNER, PKG, 'Withdraw', [])], { signer: OWNER, gasKey: 'Approve' })).rejects.toMatchObject({
      kind: 'failed',
      log: 'behalf: amount exceeds free funds',
      hash: 'h',
    })
  })

  it('treats a success response with a deliver error as failed', async () => {
    const f = fakeAdena({
      DoContract: vi.fn(async () => ok('TRANSACTION_SUCCESS', { hash: 'h', deliverTx: { ResponseBase: { Error: { x: 1 }, Log: 'panic' } } })),
    })
    await expect(createWallet(env(f.a)).sign([mCall(OWNER, PKG, 'Approve', [])], { signer: OWNER, gasKey: 'Approve' })).rejects.toMatchObject({ kind: 'failed', log: 'panic' })
  })

  it('fans out account changes', async () => {
    const f = fakeAdena()
    const w = createWallet(env(f.a))
    const seen: Array<string | null> = []
    const off = w.onAccountChange((a) => seen.push(a))
    f.emit('changedAccount', OTHER)
    off()
    f.emit('changedAccount', OWNER)
    expect(seen).toEqual([OTHER])
    expect(f.a.On).toHaveBeenCalledTimes(2)
  })
})

describe('firstResult', () => {
  it.each([
    ['("ok" string)\n\n', 'ok'],
    ['("expired" string)\n\n', 'expired'],
    ['(7 uint64)\n\n', '7'],
    ['("needs_approval:3.p.1" string)\n', 'needs_approval:3.p.1'],
    ['("a \\"q\\"" string)', 'a "q"'],
    ['', undefined],
  ])('%j', (out, want) => {
    expect(firstResult(out)).toBe(want)
  })
})
