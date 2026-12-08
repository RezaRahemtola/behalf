import { chromium, type BrowserContext, type Page } from '@playwright/test'
import fs from 'node:fs'
import { ROOT } from './chain'

// The real Adena extension (make adena) in a persistent Chromium profile.
// Selectors and click positions follow Adena 1.23's onboarding screens at a
// 1280x900 viewport; its custom checkboxes are divs without a role.

const EXT = ROOT + '/.cache/adena/ext'
const PROFILE = ROOT + '/.cache/webapp-e2e/profile'
export const PASSWORD = 'LocalDevOnly-123'

export interface Wallet {
  ctx: BrowserContext
  extId: string
}

export async function launch(): Promise<Wallet> {
  if (!process.env.HEADED) throw new Error('HEADED=1 is required: Adena popups never open headless')
  if (!fs.existsSync(EXT + '/manifest.json')) throw new Error('no Adena: run make adena')
  fs.rmSync(PROFILE, { recursive: true, force: true })
  const ctx = await chromium.launchPersistentContext(PROFILE, {
    headless: false,
    viewport: { width: 1280, height: 900 },
    args: [`--disable-extensions-except=${EXT}`, `--load-extension=${EXT}`],
  })
  let [sw] = ctx.serviceWorkers()
  if (!sw) sw = await ctx.waitForEvent('serviceworker', { timeout: 30_000 })
  return { ctx, extId: sw.url().split('/')[2]! }
}

// Adena's screens animate in: a click right after the previous one can land
// on the outgoing screen.
const SETTLE = 700

async function byText(p: Page, text: string) {
  await p.getByText(text, { exact: true }).first().click()
  await p.waitForTimeout(SETTLE)
}

async function button(p: Page, text: string) {
  await p.locator(`button:has-text("${text}"):enabled`).first().click()
  await p.waitForTimeout(SETTLE)
}

// Each word goes through the keyboard: fill() does not reach Adena's form.
async function words(p: Page, file: string) {
  const ws = fs.readFileSync(file, 'utf8').trim().split(/\s+/)
  await byText(p, ws.length === 24 ? '24 words' : '12 words')
  const inputs = p.locator('input')
  for (let i = 0; i < ws.length; i++) {
    await inputs.nth(i).click()
    await p.keyboard.type(ws[i]!)
  }
  // "This will only be stored on this device" checkbox.
  const box = await p.getByText('This will only be stored on this device', { exact: false }).boundingBox()
  await p.mouse.click(box!.x - 18, box!.y + box!.height / 2)
  await button(p, 'Next')
}

async function standardImport(p: Page) {
  await button(p, 'Standard Wallets')
  await button(p, 'Import Existing Wallet')
  await button(p, 'Next')
}

// onboard imports the owner's seed as Account 1, sets the password, then adds
// the second seed's first address as Account 2.
export async function onboard(w: Wallet, owner: string, second: string, secondAddr: string) {
  const p = w.ctx.pages().find((x) => x.url().includes('register.html')) ?? (await w.ctx.newPage())
  if (!p.url().includes('register.html')) await p.goto(`chrome-extension://${w.extId}/register.html`)
  await standardImport(p)
  await button(p, 'Next')
  await byText(p, 'Nobody')
  await button(p, 'Next')
  await byText(p, 'Ignore the request and end the conversation')
  await button(p, 'Next')
  await byText(p, 'A Secure Offline Environment')
  await button(p, 'Next')
  await button(p, 'Next')
  await words(p, owner)
  await p.waitForTimeout(SETTLE)
  await p.locator('input[placeholder="Password"]').fill(PASSWORD)
  await p.locator('input[placeholder="Confirm Password"]').fill(PASSWORD)
  // "I agree to the Terms of Use" checkbox.
  await p.mouse.click(374, 583)
  await button(p, 'Save')
  await p.getByText('You’re All Set!').waitFor()
  await p.close()

  const pop = await openPopup(w)
  await pop.mouse.click(60, 25)
  const reg = w.ctx.waitForEvent('page')
  // Opens the register page in a new tab and closes the popup.
  await pop.locator('button:has-text("Add Account")').click()
  const r = await reg
  await r.waitForLoadState()
  await r.waitForTimeout(SETTLE)
  await standardImport(r)
  await words(r, second)
  await r.getByText('Select Accounts').waitFor()
  await r.waitForTimeout(SETTLE)
  const row = await r.getByText(secondAddr, { exact: true }).boundingBox()
  await r.mouse.click(885, row!.y + row!.height / 2)
  await button(r, 'Next')
  await r.getByText('Account Added!').waitFor()
  await r.close()
  if (!pop.isClosed()) await pop.close()
}

// openPopup opens Adena's popup UI in a tab, unlocked.
export async function openPopup(w: Wallet): Promise<Page> {
  const p = await w.ctx.newPage()
  await p.setViewportSize({ width: 360, height: 600 })
  await p.goto(`chrome-extension://${w.extId}/popup.html`)
  await p.waitForLoadState()
  await p.waitForTimeout(1500)
  if (p.url().includes('login')) {
    await p.locator('input[type=password]').fill(PASSWORD)
    await p.getByRole('button', { name: 'Unlock' }).click()
    await p.waitForURL(/#\/wallet/)
  }
  return p
}

// switchAccount selects Adena's account by its list name ("Account 1").
export async function switchAccount(w: Wallet, name: string) {
  const p = await openPopup(w)
  await p.mouse.click(60, 25)
  await p.waitForURL(/accounts/)
  await p.getByText(name, { exact: true }).last().click()
  await p.waitForTimeout(1000)
  await p.close()
}

// popup runs trigger, then clicks each label in the Adena popup windows it
// opens, in order; a label may sit on the same window or a new one. Before
// each click, shot (when given) records the popup.
export async function popup(w: Wallet, trigger: () => Promise<unknown>, labels: string[], shot?: (p: Page, label: string) => Promise<void>): Promise<void> {
  let next = w.ctx.waitForEvent('page', { predicate: (p) => p.url().startsWith('chrome-extension://'), timeout: 30_000 })
  await trigger()
  let p = await next
  for (const label of labels) {
    await p.waitForLoadState()
    const b = p.getByRole('button', { name: label, exact: true })
    await b.waitFor({ timeout: 30_000 })
    await expectEnabled(b)
    if (shot) await shot(p, label)
    next = w.ctx.waitForEvent('page', { predicate: (x) => x.url().startsWith('chrome-extension://'), timeout: 4_000 })
    await b.click()
    const np = await next.catch(() => null)
    if (np) p = np
  }
}

async function expectEnabled(b: ReturnType<Page['getByRole']>) {
  for (let i = 0; i < 60; i++) {
    if (await b.isEnabled()) return
    await new Promise((r) => setTimeout(r, 500))
  }
  throw new Error('popup button stays disabled')
}
