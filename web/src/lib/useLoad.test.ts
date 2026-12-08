import { act, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { RELOAD_RETRIES, RELOAD_RETRY_MS, useLoad } from './useLoad'

afterEach(() => vi.useRealTimers())

const flush = async () => {
  for (let i = 0; i < 5; i++) await act(async () => {})
}

describe('useLoad', () => {
  it('retries a failed reload and shows the fresh data', async () => {
    vi.useFakeTimers()
    const answers = [() => Promise.resolve(1), () => Promise.reject(new Error('429')), () => Promise.resolve(2)]
    let i = 0
    const { result } = renderHook(() => useLoad('k', () => answers[Math.min(i++, 2)]!()))
    await flush()
    expect(result.current.data).toBe(1)
    act(() => result.current.reload())
    await flush()
    expect(result.current.data).toBe(1)
    expect(result.current.error).toBeInstanceOf(Error)
    await act(async () => vi.advanceTimersByTime(RELOAD_RETRY_MS))
    await flush()
    expect(result.current.data).toBe(2)
    expect(result.current.error).toBeUndefined()
  })

  it('stops after its retries and never retries a first load', async () => {
    vi.useFakeTimers()
    let calls = 0
    let fail = false
    const { result } = renderHook(() =>
      useLoad('k', () => {
        calls++
        return fail ? Promise.reject(new Error('down')) : Promise.resolve(1)
      }),
    )
    await flush()
    fail = true
    act(() => result.current.reload())
    for (let r = 0; r < RELOAD_RETRIES + 3; r++) {
      await flush()
      await act(async () => vi.advanceTimersByTime(RELOAD_RETRY_MS))
    }
    expect(calls).toBe(2 + RELOAD_RETRIES)

    calls = 0
    const first = renderHook(() =>
      useLoad('x', () => {
        calls++
        return Promise.reject(new Error('down'))
      }),
    )
    await flush()
    await act(async () => vi.advanceTimersByTime(RELOAD_RETRY_MS * 3))
    await flush()
    expect(calls).toBe(1)
    expect(first.result.current.error).toBeInstanceOf(Error)
  })
})
