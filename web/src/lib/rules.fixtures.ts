// Mirror of gno/p/policy/parse_test.gno. Keep in sync: rules.test.ts checks
// the case counts against that file.

export const addr1 = 'g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5'
export const addr2 = 'g1u7y667z64x2h7vc6fmpcprgey4ck233jaww9zq'
const p = ';payees=' + addr1

// TestRejections
export const rejections: Array<[name: string, input: string, error: string]> = [
  ['empty', '', 'policy: budget: required'],
  ['no payees', 'budget=100', 'policy: payees: required'],
  ['zero budget', 'budget=0' + p, 'policy: budget: must be > 0'],
  ['dup key', 'budget=100;budget=200' + p, 'policy: budget: duplicate key'],
  ['unknown key', 'budget=100;foo=1' + p, 'policy: foo: unknown key'],
  ['empty value', 'budget=' + p, 'policy: budget: empty value'],
  ['empty entry', 'budget=100;;payees=' + addr1, 'policy: empty entry'],
  ['no equals', 'budget=100;max' + p, 'policy: max: missing value'],
  ['space', 'budget=100; max=5' + p, 'policy: spaces not allowed'],
  ['negative', 'budget=-1' + p, 'policy: budget: negative'],
  ['non-integer', 'budget=1.5' + p, 'policy: budget: invalid integer'],
  ['overflow', 'budget=9223372036854775808' + p, 'policy: budget: invalid integer'],
  ['neg max', 'budget=100;max=-5' + p, 'policy: max: negative'],
  ['recurrence zero', 'budget=100;recurrence=0' + p, 'policy: recurrence: must be >= 1'],
  ['recurrence junk', 'budget=100;recurrence=x' + p, 'policy: recurrence: invalid integer'],
  ['min>max', 'budget=100;min=20;max=10' + p, 'policy: min: must be <= max'],
  ['min>max_per_call', 'budget=100;min=20;max_per_call=10' + p, 'policy: min: must be <= max'],
  ['approve==max', 'budget=100;max=50;approve_above=50' + p, 'policy: approve_above: must be < max'],
  ['approve>max', 'budget=100;max=50;approve_above=60' + p, 'policy: approve_above: must be < max'],
  ['approve>=max_per_call', 'budget=100;max=50;max_per_call=20;approve_above=20' + p, 'policy: approve_above: must be < max'],
  ['approve>=budget', 'budget=100;approve_above=100' + p, 'policy: approve_above: must be < budget'],
  ['period_budget>budget', 'budget=100;period_budget=101' + p, 'policy: period_budget: must be <= budget'],
  ['sub_max>budget', 'budget=100;sub_max=101' + p, 'policy: sub_max: must be <= budget'],
  ['expires<=not_before', 'budget=100;not_before=5;expires=5' + p, 'policy: expires: must be > not_before'],
  ['expires<not_before', 'budget=100;not_before=5;expires=4' + p, 'policy: expires: must be > not_before'],
  ['bad period', 'budget=100;period=month' + p, 'policy: period: must be hour, day or week'],
  ['ref is not a rule', 'budget=100;ref=x' + p, 'policy: ref: unknown key'],
  ['tab', 'budget=100;\tmax=5' + p, 'policy: spaces not allowed'],
  ['newline', 'budget=100;max=5\n' + p, 'policy: spaces not allowed'],
  ['leading semicolon', ';budget=100' + p, 'policy: empty entry'],
  ['trailing semicolon', 'budget=100' + p + ';', 'policy: empty entry'],
  ['double equals', 'budget=1=2' + p, 'policy: budget: invalid integer'],
  ['bad checksum payee', 'budget=100;payees=g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf1', 'policy: payees: invalid payee g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf1'],
  ['short g1 payee', 'budget=100;payees=g1jg8mtutu9', 'policy: payees: invalid payee g1jg8mtutu9'],
  ['realm dotdot', 'budget=100;payees=gno.land/r/a/../b', 'policy: payees: invalid payee gno.land/r/a/../b'],
  ['realm empty seg', 'budget=100;payees=gno.land/r/a//b', 'policy: payees: invalid payee gno.land/r/a//b'],
  ['realm trailing slash', 'budget=100;payees=gno.land/r/a/', 'policy: payees: invalid payee gno.land/r/a/'],
  ['realm uppercase', 'budget=100;payees=gno.land/r/Abc', 'policy: payees: invalid payee gno.land/r/Abc'],
  ['realm bad char', 'budget=100;payees=gno.land/r/a:b', 'policy: payees: invalid payee gno.land/r/a:b'],
  ['bad payee', 'budget=100;payees=notanaddress', 'policy: payees: invalid payee notanaddress'],
  ['bad realm payee', 'budget=100;payees=gno.land/p/x', 'policy: payees: invalid payee gno.land/p/x'],
  ['empty payee item', 'budget=100;payees=' + addr1 + ',', 'policy: payees: invalid payee '],
  ['dup payee', 'budget=100;payees=' + addr1 + ',' + addr1, 'policy: payees: duplicate payee ' + addr1],
]

// TestBoundaryAccepted
export const boundaryAccepted = [
  'budget=9223372036854775807' + p,
  'budget=100;period_budget=100;sub_max=100;approve_above=99' + p,
  'budget=100;min=10;max=10' + p,
  'budget=100;not_before=5;expires=6' + p,
  'budget=100;period=hour' + p,
  'budget=100;min=0;max=0;recurrence=1' + p,
]

// TestRoundTrip
export const roundTrip = [
  'budget=100;payees=' + addr1,
  'max_per_call=30;max=50;payees=gno.land/r/demo/shop,' + addr1 +
    ';budget=1000;period=hour;recurrence=2;approve_above=10;sub_max=5;min=1;not_before=1;expires=2;period_budget=40',
]

const shop = 'gno.land/r/demo/shop'
const cafe = 'gno.land/r/demo/cafe'

// TestParseCharge rejections
export const chargeRejections: Array<[input: string, error: string]> = [
  ['budget=100;payees=' + shop + ';charge=' + addr1, 'policy: charge: not a realm payee ' + addr1],
  ['budget=100;payees=' + shop + ';charge=' + cafe, 'policy: charge: not in payees ' + cafe],
  ['budget=100;payees=' + shop + ';charge=' + shop + ',' + shop, 'policy: charge: duplicate payee ' + shop],
  ['budget=100;payees=' + shop + ';charge=', 'policy: charge: empty value'],
  ['budget=100;payees=' + shop + ';charge=gno.land/p/demo/x', 'policy: charge: not a realm payee gno.land/p/demo/x'],
]

// Canonical strings asserted by TestParseCharge and TestStringCanonical.
export const canonical: Array<[input: string, want: string]> = [
  [
    'budget=100;payees=' + addr1 + ',' + shop + ',' + cafe + ';charge=' + cafe + ',' + shop,
    'budget=100;charge=' + cafe + ',' + shop + ';payees=' + addr1 + ',' + shop + ',' + cafe + ';period=day',
  ],
  ['payees=' + addr2 + ',' + addr1 + ';max_per_call=30;budget=100', 'budget=100;max=30;payees=' + addr2 + ',' + addr1 + ';period=day'],
  ['budget=100;payees=' + shop, 'budget=100;payees=' + shop + ';period=day'],
]
