import { execFileSync } from 'node:child_process'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

// Chain-side setup and checks through gnokey and the dev keybase: the agent
// side of a flow (an agent's Authorize, a TAP's mandate) is not the app's job.

export const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const GNOKEY = ROOT + '/.cache/bin/gnokey'
const KB = ROOT + '/.cache/dev-keys'
const RPC = '127.0.0.1:26657'
export const NS = 'g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5'
export const BEHALF = `gno.land/r/${NS}/behalf/v0`
export const INFERENCE = `gno.land/r/${NS}/agents/inference/v0`
export const APP = 'http://127.0.0.1:8090/app'

function key(name: string): { addr: string; pub: string } {
  const line = execFileSync(GNOKEY, ['list', '-home', KB], { encoding: 'utf8' })
    .split('\n')
    .find((l) => l.includes(`. ${name} (local)`))
  if (!line) throw new Error('no key ' + name)
  return { addr: /addr: (g1[a-z0-9]+)/.exec(line)![1]!, pub: /pub: (gpub1[a-z0-9]+)/.exec(line)![1]! }
}
export const addr = (name: string) => key(name).addr
export const pub = (name: string) => key(name).pub

export const now = () => Math.floor(Date.now() / 1000)

// call signs FUNC on r/behalf as signer (a session key when master is set)
// and returns the first return value, unquoted.
export function call(signer: string, func: string, args: (string | number)[], opts: { master?: string; send?: string; pkg?: string } = {}): string {
  const a = ['maketx', 'call', '-pkgpath', opts.pkg ?? BEHALF, '-func', func]
  for (const x of args) a.push('-args', String(x))
  if (opts.master) a.push('-master', opts.master)
  if (opts.send) a.push('-send', opts.send)
  a.push('-gas-fee', '1000000ugnot', '-gas-wanted', '80000000', '-chainid', 'dev', '-remote', RPC, '-home', KB, '-insecure-password-stdin', signer)
  const out = execFileSync(GNOKEY, a, { input: '\n', encoding: 'utf8' })
  const line = out.split('\n').find((l) => l.startsWith('('))
  const m = line && /^\("?(.*?)"? [a-z0-9.]+\)$/.exec(line)
  if (!m) throw new Error(`${func}: no result\n${out}`)
  return m[1]!
}

export function qeval(expr: string): string {
  return execFileSync(GNOKEY, ['query', '-remote', RPC, 'vm/qeval', '-data', `${BEHALF}.${expr}`], { encoding: 'utf8' })
}

// grantJSON reads GetGrant(id) as an object.
export function grantJSON(id: string): Record<string, unknown> {
  const m = /data: \("(.*)" string\)/.exec(qeval(`GetGrant(${id})`))
  if (!m) throw new Error('no grant ' + id)
  return JSON.parse(JSON.parse('"' + m[1] + '"')) as Record<string, unknown>
}

export function balance(address: string): bigint {
  const out = execFileSync(GNOKEY, ['query', '-remote', RPC, 'bank/balances/' + address], { encoding: 'utf8' })
  return BigInt(/"(\d+)ugnot"/.exec(out)?.[1] ?? '0')
}

export function sessions(address: string): string {
  try {
    return execFileSync(GNOKEY, ['query', '-remote', RPC, `auth/accounts/${address}/sessions`], { encoding: 'utf8' })
  } catch {
    return ''
  }
}

// ap2Issue runs clients/ap2 issue for grant gid and returns its JSON output.
export function ap2Issue(gid: string, dir: string): string {
  const cli = (args: string[]) =>
    execFileSync('uv', ['run', '-q', 'cli.py', ...args], { cwd: ROOT + '/clients/ap2', encoding: 'utf8' })
  cli(['keygen', 'p256', '--kid', 'tap', '-o', dir + '/tap.jwk'])
  cli(['keygen', 'p256', '--kid', 'agent', '-o', dir + '/agent.jwk'])
  const vk = /[0-9a-f]{64}/.exec(cli(['keygen', 'ed25519', '-o', dir + '/verifier.key']))![0]
  return cli(['issue', '--rpc', 'http://' + RPC, '--escrow', BEHALF, '--chain-id', 'dev', '--tap-key', dir + '/tap.jwk', '--agent-pub', dir + '/agent.jwk.pub', '--grant', gid, '--verifier-key', vk, '-o', dir + '/open.sdjwt'])
}
