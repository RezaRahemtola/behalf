import type { Page } from '@playwright/test'
import fs from 'node:fs'
import { ROOT } from './chain'

export const SHOTS = ROOT + '/.cache/webapp-shots'

// shooter numbers each flow's screenshots: <flow>/NN-<name>.png.
export function shooter(flow: string) {
  const dir = `${SHOTS}/${flow}`
  fs.rmSync(dir, { recursive: true, force: true })
  fs.mkdirSync(dir, { recursive: true })
  let n = 0
  return async (page: Page, name: string, fullPage = false) => {
    n++
    // A full-page capture keeps the scroll offset: the sticky header would
    // land mid-page.
    if (fullPage) await page.evaluate(() => window.scrollTo(0, 0))
    await page.screenshot({ path: `${dir}/${String(n).padStart(2, '0')}-${name}.png`, fullPage })
  }
}
