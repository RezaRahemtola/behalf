import { describe, expect, it } from 'vitest'
import { coins, parseUgnot, toGnot, toUgnot } from './units'

describe('units', () => {
  it.each([
    ['1', 1000000n],
    ['1.5', 1500000n],
    ['0.000001', 1n],
    ['0', 0n],
    ['007.25', 7250000n],
    [' 2 ', 2000000n],
    ['9223372036854.775807', 9223372036854775807n],
  ])('toUgnot(%s)', (s, want) => {
    expect(toUgnot(s)).toBe(want)
  })

  it.each(['', '.5', '1.', '1.0000001', '-1', '1e3', '1,5', 'abc', '9223372036854.775808', '0x10'])('toUgnot rejects %s', (s) => {
    expect(toUgnot(s)).toBeNull()
  })

  it.each([
    [0n, '0'],
    [1n, '0.000001'],
    [1500000n, '1.5'],
    [10000000n, '10'],
    [100000n, '0.1'],
    [-2500000n, '-2.5'],
    ['9223372036854775807', '9223372036854.775807'],
    [123, '0.000123'],
  ])('toGnot(%s)', (v, want) => {
    expect(toGnot(v)).toBe(want)
  })

  it('round-trips', () => {
    for (const s of ['0.000001', '1.5', '12345.678901', '10']) expect(toGnot(toUgnot(s)!)).toBe(s)
  })

  it('parses canonical ugnot only', () => {
    expect(parseUgnot('1500000')).toBe(1500000n)
    expect(parseUgnot('0')).toBe(0n)
    for (const s of ['01', '-1', '1.0', '', '9223372036854775808']) expect(parseUgnot(s)).toBeNull()
    expect(coins(3000000n)).toBe('3000000ugnot')
  })
})
