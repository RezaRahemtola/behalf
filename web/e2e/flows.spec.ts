import { expect, test, type Page } from '@playwright/test'
import fs from 'node:fs'
import { launch, onboard, openPopup, popup, switchAccount, type Wallet } from './adena'
import { addr, ap2Issue, APP, call, grantJSON, now, pub, qeval, ROOT, sessions } from './chain'
import { shooter, SHOTS } from './shots'
import { recordTxs, type TxRecord } from './txlog'

// The click-through: each flow builds on the chain state the earlier ones
// left (grant ids, holds, sessions), so they run in order on one wallet.
// Account 1 is alice (the owner), Account 2 the dev-seed approver.

const KB = ROOT + '/.cache/dev-keys'
const OUT = ROOT + '/.cache/webapp-e2e'
let w: Wallet
let app: Page
const txs: TxRecord[] = []
const alice = addr('alice')
const approver = addr('approver')
const extAgent = addr('ext-agent')
const payee = addr('payee')
const child = addr('child')
const ids: Record<string, string> = {}

test.describe.configure({ mode: 'serial' })

test.beforeAll(async () => {
  w = await launch()
  await onboard(w, KB + '/alice.mnemonic', KB + '/approver.mnemonic', approver)
  await switchAccount(w, 'Account 1')
  app = await w.ctx.newPage()
  recordTxs(app, () => test.info().title.split(' ')[0]!, txs)
})

test.afterAll(async () => {
  fs.mkdirSync(OUT, { recursive: true })
  fs.writeFileSync(OUT + '/txs.json', JSON.stringify({ ids, txs }, null, 1))
  await w?.ctx.close()
})

// unlocked unlocks Adena if its auto-lock kicked in, then lets the app see
// the account again.
async function unlocked() {
  await (await openPopup(w)).close()
  await app.bringToFront()
  await refocus()
  await expect(app.getByRole('banner').getByTitle(/^g1/)).toBeVisible()
}

// Playwright keeps every page focused and visible: the focus a user gives
// the tab when coming back from Adena is dispatched by hand.
const refocus = () => app.evaluate(() => window.dispatchEvent(new Event('focus')))

async function sign(trigger: () => Promise<unknown>, shot?: (p: Page, name: string) => Promise<void>) {
  await unlocked()
  try {
    await popup(w, trigger, ['Approve'], shot ? (p) => shot(p, 'adena-approve') : undefined)
  } catch (e) {
    // No popup: the app refused or failed before Adena; say what it shows.
    const alerts = await app.getByRole('alert').allTextContents()
    throw new Error(`${String(e)}\napp alerts: ${JSON.stringify(alerts)}`, { cause: e })
  }
}

// asAgent signs as the external agent's session key on alice's account.
const asAgent = (func: string, args: (string | number)[]) => call('ext-agent', func, args, { master: 'alice' })

// toAccount switches Adena's account; one this site never connected asks
// to connect first.
async function toAccount(name: 'Account 1' | 'Account 2', expected: string, shot?: (p: Page, name: string) => Promise<void>) {
  await switchAccount(w, name)
  await app.bringToFront()
  await refocus()
  const connect = app.getByRole('banner').getByRole('button', { name: 'Connect Adena' })
  await expect(app.getByTitle(expected).first().or(connect)).toBeVisible()
  if (await connect.isVisible()) {
    if (shot) await shot(app, 'switched-not-connected')
    await popup(w, () => connect.click(), ['Connect'])
  }
  await expect(app.getByTitle(expected).first()).toBeVisible()
}

test('01 connect: wallet on Mainnet, the app switches it to Local', async () => {
  const shot = shooter('01-connect')
  await app.goto(APP + '/grants')
  await expect(app.getByText('Connect your wallet')).toBeVisible()
  await shot(app, 'not-connected')
  await popup(w, () => app.getByRole('button', { name: 'Connect Adena' }).first().click(), ['Connect', 'Switch'], (p, l) => shot(p, 'adena-' + l.toLowerCase()))
  await expect(app.getByTitle(alice)).toBeVisible()
  await expect(app.getByText('No grants yet')).toBeVisible()
  await shot(app, 'connected-empty')
})

test('02 grant for the bridge agent: OpenGrant + create_session in one tx, then bound', async () => {
  const shot = shooter('02-grant-bridge')
  await app.goto(APP + '/grants/new')
  await app.getByLabel('Bridge agent').check()
  await shot(app, 'agent')
  await app.getByRole('button', { name: 'Next: limits' }).click()
  await app.getByLabel('Total budget').fill('5')
  await app.getByLabel('Max per payment').fill('3')
  await app.getByRole('button', { name: 'Review' }).click()
  await expect(app.getByText('Fix the highlighted fields.')).toBeVisible()
  await shot(app, 'limits-period-over-budget', true)
  await app.getByLabel('Cap per period').fill('5')
  await app.getByRole('button', { name: /\+ inference/ }).click()
  await app.getByPlaceholder('g1… or gno.land/r/…').fill(payee)
  await app.getByRole('button', { name: 'Add', exact: true }).click()
  await app.getByLabel('Ask for approval above').fill('2')
  await shot(app, 'limits', true)
  await app.getByRole('button', { name: 'Review' }).click()
  await expect(app.getByRole('button', { name: 'Sign in Adena' })).toBeVisible()
  await shot(app, 'review', true)
  await sign(() => app.getByRole('button', { name: 'Sign in Adena' }).click(), shot)
  const open = app.getByText(/^Grant #\d+ is open\.$/)
  await expect(open).toBeVisible()
  ids.demo = /#(\d+)/.exec((await open.textContent())!)![1]!
  await expect(app.getByText('Rules match')).toBeVisible()
  await expect(app.getByText('is live with its new key.')).toBeVisible()
  await expect(app.getByText('Listed in your grants.')).toBeVisible()
  await shot(app, 'opened', true)
  const agent = grantJSON(ids.demo!).agent as string
  expect(sessions(alice)).toContain(agent)
})

test('03 grants for an own agent (pasted key, two messages) and an account agent', async () => {
  const shot = shooter('03-grant-own-and-account')
  await app.goto(APP + '/grants/new')
  await app.getByLabel('My own agent').check()
  await app.getByLabel('Agent public key').fill(pub('ext-agent'))
  await expect(app.getByTitle(extAgent)).toBeVisible()
  await shot(app, 'agent-key')
  await app.getByRole('button', { name: 'Next: limits' }).click()
  await app.getByLabel('Total budget').fill('4')
  await app.getByLabel('Cap per period').fill('')
  await app.getByLabel('Max per payment').fill('1')
  await app.getByPlaceholder('g1… or gno.land/r/…').fill(payee)
  await app.getByRole('button', { name: 'Add', exact: true }).click()
  await app.getByLabel('Ask for approval above').fill('0.5')
  await app.getByLabel('Someone else').check()
  await app.getByLabel('Approver address').fill(approver)
  await app.getByLabel('Sub-delegation cap').fill('1')
  await shot(app, 'limits', true)
  await app.getByRole('button', { name: 'Review' }).click()
  await shot(app, 'review', true)
  await sign(() => app.getByRole('button', { name: 'Sign in Adena' }).click(), shot)
  const open = app.getByText(/^Grant #\d+ is open\.$/)
  await expect(open).toBeVisible()
  ids.own = /#(\d+)/.exec((await open.textContent())!)![1]!
  await expect(app.getByText('Rules match')).toBeVisible()
  await shot(app, 'opened', true)
  expect(sessions(alice)).toContain(extAgent)

  await app.goto(APP + '/grants/new')
  await app.getByLabel('Agent with its own account').check()
  await app.getByLabel('Agent address').fill(child)
  await app.getByRole('button', { name: 'Next: limits' }).click()
  await app.getByLabel('Total budget').fill('1')
  await app.getByLabel('Cap per period').fill('')
  await app.getByLabel('Max per payment').fill('')
  await app.getByLabel('Ask for approval above').fill('')
  await app.getByPlaceholder('g1… or gno.land/r/…').fill(payee)
  await app.getByRole('button', { name: 'Add', exact: true }).click()
  await app.getByRole('button', { name: 'Review' }).click()
  await shot(app, 'account-review', true)
  await sign(() => app.getByRole('button', { name: 'Sign in Adena' }).click())
  const open2 = app.getByText(/^Grant #\d+ is open\.$/)
  await expect(open2).toBeVisible()
  ids.account = /#(\d+)/.exec((await open2.textContent())!)![1]!
  await expect(app.getByText('Rules match')).toBeVisible()
  await app.goto(APP + '/grants')
  await expect(app.getByRole('link', { name: new RegExp('#' + ids.account) }).first()).toBeVisible()
  await shot(app, 'grants', true)
})

test('04 demo: hire inference, paid from the grant, then the receipt', async () => {
  const shot = shooter('04-demo-hire')
  await app.goto(APP + '/demo')
  await expect(app.getByRole('button', { name: 'Hire inference' })).toBeEnabled()
  await shot(app, 'ready')
  await app.getByRole('button', { name: 'Hire inference' }).click()
  await expect(app.getByText(/^Paid .* GNOT and got the answer$/)).toBeVisible({ timeout: 90_000 })
  await shot(app, 'hired')
  await app.getByRole('link', { name: 'receipt' }).first().click()
  await expect(app.getByRole('heading', { name: 'Payment receipt' })).toBeVisible()
  await expect(app.getByText('captured').first()).toBeVisible()
  await shot(app, 'receipt', true)
})

test('05 demo: a payee from a prompt injection is refused on chain', async () => {
  const shot = shooter('05-demo-injection')
  await app.goto(APP + '/demo')
  await app.getByRole('button', { name: 'Try a payee from a prompt injection' }).click()
  await expect(app.getByText('refused on chain').last()).toBeVisible({ timeout: 60_000 })
  await shot(app, 'refused')
})

test('06 over threshold: demo asks, owner approves, agent retries; then a separate approver', async () => {
  const shot = shooter('06-approve')
  await app.goto(APP + '/demo')
  await app.getByRole('button', { name: 'Buy 2.5 GNOT dataset' }).click()
  await expect(app.getByText('Above your approval threshold: asking you')).toBeVisible({ timeout: 60_000 })
  const card = app.locator('[data-task]').first()
  await expect(card.getByRole('button', { name: 'Approve' })).toBeEnabled()
  await shot(app, 'asked')
  await sign(() => card.getByRole('button', { name: 'Approve' }).click(), shot)
  await expect(app.getByText('You approved it on chain')).toBeVisible()
  await expect(app.getByText(/^Paid: 2\.5 GNOT held for the dataset seller$/)).toBeVisible({ timeout: 60_000 })
  await shot(app, 'retried-paid')
  await app.setViewportSize({ width: 1920, height: 1080 })
  await app.waitForTimeout(500)
  await shot(app, 'demo-1920')
  await app.setViewportSize({ width: 1280, height: 900 })

  // The own agent's grant names the dev-seed approver: Adena switches account.
  const r = asAgent('Authorize', [ids.own!, payee, 800_000, 'over-1', now() + 3600, ''])
  expect(r).toMatch(/^needs_approval:/)
  ids.task1 = r.slice('needs_approval:'.length)
  await toAccount('Account 2', approver, shot)
  await app.goto(APP + '/approvals')
  const req = app.locator(`[data-task="${ids.task1}"]`)
  await expect(req.getByRole('button', { name: 'Approve' })).toBeEnabled()
  await shot(app, 'approver-inbox', true)
  await sign(() => req.getByRole('button', { name: 'Approve' }).click())
  await expect(req.getByText('Approved, confirmed on chain.')).toBeVisible()
  await shot(app, 'approver-approved')
  expect(asAgent('Authorize', [ids.own!, payee, 800_000, 'over-1', now() + 3600, ''])).toBe(`ok:${ids.own}/over-1`)
})

test('07 reject: the approver refuses, the payment id is dead', async () => {
  const shot = shooter('07-reject')
  const r = asAgent('Authorize', [ids.own!, payee, 900_000, 'over-2', now() + 3600, ''])
  ids.task2 = r.slice('needs_approval:'.length)
  await app.goto(APP + '/approvals/' + ids.task2)
  const req = app.locator(`[data-task="${ids.task2}"]`)
  await expect(req.getByRole('button', { name: 'Reject' })).toBeEnabled()
  await sign(() => req.getByRole('button', { name: 'Reject' }).click(), shot)
  await expect(req.getByText('Rejected, confirmed on chain.')).toBeVisible()
  await shot(app, 'rejected')
  expect(asAgent('Authorize', [ids.own!, payee, 900_000, 'over-2', now() + 3600, ''])).not.toMatch(/^ok:/)
})

test('08 approve after the deadline: the chain answers expired, the card says so', async () => {
  const shot = shooter('08-approve-expired')
  const deadline = now() + 40
  const r = asAgent('Authorize', [ids.own!, payee, 700_000, 'over-3', deadline, ''])
  ids.task3 = r.slice('needs_approval:'.length)
  await app.goto(APP + '/approvals/' + ids.task3)
  const req = app.locator(`[data-task="${ids.task3}"]`)
  await expect(req.getByRole('button', { name: 'Approve' })).toBeEnabled()
  await shot(app, 'pending')
  // The app's button disappears at the deadline: open the popup before it
  // and approve in Adena after it.
  await unlocked()
  await popup(w, () => req.getByRole('button', { name: 'Approve' }).click(), ['Approve'], async (p) => {
    await shot(p, 'adena-approve')
    while (now() < deadline + 3) await p.waitForTimeout(1000)
  })
  await expect(req.getByText('This request expired.')).toBeVisible()
  await shot(app, 'expired')
  expect(qeval(`GetTaskStatus("${ids.task3}")`)).toMatch(/CANCELED|expired/)
  const last = txs.at(-1)!
  expect(last.funcs).toEqual(['Approve'])
  await toAccount('Account 1', alice)
})

test('09 delegate: a sub-grant to another agent', async () => {
  const shot = shooter('09-delegate')
  await app.goto(APP + '/grants/' + ids.own)
  await app.getByRole('button', { name: /Create a sub-grant/ }).click()
  const dlg = app.getByRole('dialog')
  await dlg.getByLabel('Sub-agent address').fill(child)
  await dlg.getByLabel('Budget').fill('0.5')
  await dlg.getByLabel(/^g1|payee/).first().check()
  await shot(app, 'form')
  await sign(() => dlg.getByRole('button', { name: 'Create in Adena' }).click())
  const made = dlg.getByText(/^Sub-grant #\d+ created\.$/)
  await expect(made).toBeVisible()
  ids.sub = /#(\d+)/.exec((await made.textContent())!)![1]!
  await shot(app, 'created')
  await dlg.getByRole('button', { name: 'Close' }).first().click()
  await expect(app.getByRole('link', { name: new RegExp('#' + ids.sub) })).toBeVisible()
  await shot(app, 'tree', true)
})

test('09b delegate to a session-key agent: its session in the same tx', async () => {
  const shot = shooter('09b-delegate-session')
  const subAgent = addr('sub-agent')
  await app.goto(APP + '/grants/' + ids.own)
  await app.getByRole('button', { name: /Create a sub-grant/ }).click()
  const dlg = app.getByRole('dialog')
  await dlg.getByLabel('Agent with a session key').check()
  await dlg.getByLabel('Sub-agent public key').fill(pub('sub-agent'))
  await expect(dlg.getByTitle(subAgent)).toBeVisible()
  await dlg.getByLabel('Budget').fill('0.4')
  await dlg.getByLabel(/^g1|payee/).first().check()
  await shot(app, 'form')
  await sign(() => dlg.getByRole('button', { name: 'Create in Adena' }).click(), shot)
  const made = dlg.getByText(/^Sub-grant #\d+ created\.$/)
  await expect(made).toBeVisible()
  ids.subSession = /#(\d+)/.exec((await made.textContent())!)![1]!
  await shot(app, 'created')
  await dlg.getByRole('button', { name: 'Close' }).first().click()
  expect(txs.at(-1)!.funcs).toEqual(['DelegateGrant', '/auth.m_create_session'])
  expect(grantJSON(ids.subSession).keyType).toBe('session')
  expect(sessions(alice)).toContain(subAgent)
  // The sub-agent pays with its new session key, within the sub-grant.
  expect(call('sub-agent', 'Authorize', [ids.subSession, payee, 100_000, 'sub-1', now() + 3600, ''], { master: 'alice' })).toBe(`ok:${ids.own}/sub-1`)
  await app.reload()
  await expect(app.getByRole('link', { name: new RegExp('#' + ids.subSession) })).toBeVisible()
  await shot(app, 'tree', true)
})

test('10 bind AP2: hash and key from clients/ap2 issue', async () => {
  const shot = shooter('10-ap2')
  const dir = OUT + '/ap2-' + Date.now()
  fs.mkdirSync(dir, { recursive: true })
  const issued = ap2Issue(ids.account!, dir)
  await app.goto(APP + '/grants/' + ids.account)
  await app.getByRole('button', { name: /Bind AP2 mandate/ }).click()
  const dlg = app.getByRole('dialog')
  await dlg.getByLabel('Paste the issue output (optional)').fill(issued)
  await dlg.getByLabel('I understand').check()
  await shot(app, 'form')
  await sign(() => dlg.getByRole('button', { name: 'Bind in Adena' }).click())
  await expect(dlg.getByText('AP2 mandate bound, confirmed on chain.')).toBeVisible()
  await shot(app, 'bound')
  await dlg.getByRole('button', { name: 'Close' }).first().click()
  await expect(app.getByText('AP2 only')).toBeVisible()
  expect(call('child', 'Authorize', [ids.account!, payee, 100_000, 'plain-1', now() + 3600, ''])).toBe('ap2_required')
})

test('11 revoke a grant and its session key in one tx; a held payment stays held', async () => {
  const shot = shooter('11-revoke')
  // Held under the threshold, to reclaim in flow 12.
  ids.reclaimDeadline = String(now() + 30)
  expect(asAgent('Authorize', [ids.own!, payee, 300_000, 'short-1', ids.reclaimDeadline, ''])).toBe(`ok:${ids.own}/short-1`)
  await app.goto(APP + '/grants/' + ids.own)
  await app.getByRole('button', { name: /^Revoke/ }).click()
  const dlg = app.getByRole('dialog')
  const also = dlg.getByLabel(/Also revoke the agent’s session key/)
  await expect(also).toBeChecked()
  await shot(app, 'dialog')
  await sign(() => dlg.getByRole('button', { name: 'Revoke grant' }).click())
  await expect(dlg.getByText('Revoked, confirmed on chain.')).toBeVisible()
  await shot(app, 'revoked')
  await dlg.getByRole('button', { name: 'Close' }).first().click()
  expect(sessions(alice)).not.toContain(extAgent)
  await shot(app, 'detail', true)
})

test('12 reclaim an expired hold, then withdraw the free funds', async () => {
  const shot = shooter('12-reclaim-withdraw')
  while (now() < Number(ids.reclaimDeadline) + 2) await app.waitForTimeout(1000)
  await app.goto(APP + '/grants/' + ids.own)
  const row = app.getByRole('row').filter({ hasText: 'short-1' })
  await expect(row.getByText('deadline passed')).toBeVisible()
  await shot(app, 'overdue', true)
  await sign(() => row.getByRole('button', { name: 'Reclaim' }).click())
  await expect(app.getByText('Reclaimed: the held amount is free again.')).toBeVisible()
  await shot(app, 'reclaimed', true)
  await app.reload()
  await app.getByRole('button', { name: /^Withdraw/ }).click()
  const dlg = app.getByRole('dialog')
  await dlg.getByRole('button', { name: 'Max' }).click()
  await shot(app, 'withdraw')
  await sign(() => dlg.getByRole('button', { name: 'Withdraw in Adena' }).click())
  await expect(dlg.getByText(/^Withdrawn .* GNOT to your account\.$/)).toBeVisible()
  await shot(app, 'withdrawn')
  await dlg.getByRole('button', { name: 'Close' }).first().click()
  const g = grantJSON(ids.own!)
  expect(g.deposit).toBe(g.held)
})

test('13 activity: the live feed shows an agent payment as it lands', async () => {
  const shot = shooter('13-activity')
  await app.goto(APP + '/activity')
  await expect(app.getByText('Live', { exact: true })).toBeVisible()
  await shot(app, 'before', true)
  call('child', 'Authorize', [ids.sub!, payee, 100_000, 'live-1', now() + 3600, ''])
  await expect(app.getByText('live-1').first()).toBeVisible({ timeout: 30_000 })
  await shot(app, 'after', true)
})

test('14 agents directory', async () => {
  const shot = shooter('14-agents')
  await app.goto(APP + '/agents')
  await expect(app.getByRole('heading', { name: 'Agents', exact: true })).toBeVisible()
  await shot(app, 'list', true)
  await app.goto(APP + '/agents/inference')
  await expect(app.getByRole('heading', { name: 'Track record' })).toBeVisible()
  await shot(app, 'inference', true)
})

test('15 account switch mid-flow: the wizard and an approval card block signing', async () => {
  const shot = shooter('15-account-switch')
  await app.goto(APP + '/grants/new')
  await app.getByLabel('Agent with its own account').check()
  await app.getByLabel('Agent address').fill(child)
  await app.getByRole('button', { name: 'Next: limits' }).click()
  await app.getByLabel('Total budget').fill('1')
  await app.getByLabel('Cap per period').fill('')
  await app.getByLabel('Max per payment').fill('')
  await app.getByPlaceholder('g1… or gno.land/r/…').fill(payee)
  await app.getByRole('button', { name: 'Add', exact: true }).click()
  await app.getByLabel('Ask for approval above').fill('')
  await app.getByRole('button', { name: 'Review' }).click()
  await expect(app.getByRole('button', { name: 'Sign in Adena' })).toBeEnabled()
  await switchAccount(w, 'Account 2')
  await app.bringToFront()
  await refocus()
  await expect(app.getByText(/^Adena switched to /)).toBeVisible()
  // Back to the first step, blocked until Adena is back on alice or the
  // wizard starts over as the new account.
  await expect(app.getByRole('button', { name: 'Next: limits' })).toBeDisabled()
  await shot(app, 'wizard-blocked', true)
  await toAccount('Account 1', alice)
  // The dev-seed request waits for the approver, not for alice.
  const seeded = /pending approval (\S+)/.exec(fs.readFileSync(ROOT + '/.cache/e2e/seed.log', 'utf8'))![1]!
  await app.goto(APP + '/approvals/' + seeded)
  const req = app.locator(`[data-task="${seeded}"]`)
  await expect(req.getByText(/^This request is for /)).toBeVisible()
  await expect(req.getByRole('button', { name: 'Approve' })).toBeDisabled()
  await shot(app, 'approval-blocked')
})

test('16 sessions page: revoke the bridge agent’s key; the demo agent is free again', async () => {
  const shot = shooter('16-sessions-revoke')
  await app.goto(APP + '/sessions')
  const row = app.getByRole('listitem').filter({ hasText: 'Behalf demo agent' })
  await expect(row.getByText('Live')).toBeVisible()
  await shot(app, 'list', true)
  await row.getByRole('button', { name: 'Revoke key' }).click()
  await shot(app, 'confirm')
  await sign(() => row.getByRole('button', { name: 'Revoke in Adena' }).click())
  // The list re-reads the chain once the revoke is confirmed: the key is gone.
  await expect(row).toHaveCount(0)
  await shot(app, 'revoked', true)
  expect(sessions(alice)).not.toContain(grantJSON(ids.demo!).agent as string)
  await app.goto(APP + '/demo')
  await expect(app.getByText('Give the agent a grant')).toBeVisible()
  await shot(app, 'demo-setup')
  await app.goto(APP + '/grants/' + ids.demo)
  await expect(app.getByText('The bridge agent’s key for this grant is gone.')).toBeVisible()
  await shot(app, 'grant-key-gone', true)
})

test('17 layouts: 390 px phone, dark theme', async () => {
  const shot = shooter('17-layouts')
  await app.setViewportSize({ width: 390, height: 844 })
  for (const p of ['grants', 'grants/' + ids.demo, 'approvals', 'activity', 'sessions', 'agents', 'demo', 'holds/' + ids.own + '/over-1']) {
    await app.goto(APP + '/' + p)
    await app.waitForTimeout(1500)
    await shot(app, 'phone-' + p.replace(/\//g, '-'), true)
  }
  await app.setViewportSize({ width: 1280, height: 900 })
  await app.goto(APP + '/grants/' + ids.own)
  await app.getByRole('button', { name: /theme|dark|light/i }).first().click()
  await app.waitForTimeout(500)
  await shot(app, 'dark-detail', true)
  await app.getByRole('button', { name: /theme|dark|light/i }).first().click()
  fs.writeFileSync(SHOTS + '/README.txt', 'Screenshots of make web-e2e; see docs/research/webapp-clickthrough.md\n')
})
