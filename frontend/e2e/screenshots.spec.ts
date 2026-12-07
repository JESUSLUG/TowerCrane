import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page } from '@playwright/test'

/**
 * Screenshots of the UI for docs/screenshots/<date>/, with sensitive data
 * covered. The UI keeps changing, so each run makes a new dated folder:
 *
 *   E2E_EMAIL=... E2E_PASSWORD=... SCREENSHOTS_REDACT='my-org,my-account' npm run screenshots
 *
 * Always covered: emails, UUIDs (user IDs...), 12-digit AWS account IDs and
 * access keys, and the signed-in user's email name; GitHub avatars are
 * hidden. SCREENSHOTS_REDACT adds words to
 * cover (organization, account or people names). SCREENSHOTS_DATE overrides
 * the folder's date (YYYY-MM-DD).
 *
 * Read-only: nothing is saved.
 */
const date = process.env.SCREENSHOTS_DATE || new Date().toLocaleDateString('en-CA') // YYYY-MM-DD, local time
const outDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../docs/screenshots', date)
// The signed-in user's email name shows on its own (e.g. "Welcome back, <name>").
const extraWords = [process.env.E2E_EMAIL?.split('@')[0], ...(process.env.SCREENSHOTS_REDACT ?? '').split(',')]
  .map((w) => w?.trim() ?? '')
  .filter((w) => w.length >= 3)

test.describe.configure({ mode: 'serial' })
test.skip(!process.env.SCREENSHOTS, 'run with npm run screenshots')
test.use({ viewport: { width: 1440, height: 900 } })

/** Covers sensitive text in the page (text, input values, titles) and hides avatars. */
async function redact(page: Page) {
  await page.evaluate((words) => {
    const block = (s: string) => '█'.repeat(Math.min(Math.max(s.length, 4), 14))
    const patterns: RegExp[] = [
      /[A-Z0-9._%+-]+@[A-Z0-9.-]+\.[A-Z]{2,}/gi, // emails
      /\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi, // UUIDs
      /\b\d{12}\b/g, // AWS account IDs
      /\bA(?:KIA|SIA)[A-Z0-9]{16}\b/g, // AWS access key IDs
      /\*{4,}[A-Z0-9]{4}\b/g, // masked access keys (the last 4 are real)
      ...words.map((w) => new RegExp(w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'gi')),
    ]
    const clean = (s: string) => patterns.reduce((acc, re) => acc.replace(re, block), s)
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
    for (let n = walker.nextNode(); n; n = walker.nextNode()) {
      const v = n.nodeValue ?? ''
      const c = clean(v)
      if (c !== v) n.nodeValue = c
    }
    document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('input, textarea').forEach((el) => {
      if (el.value) el.value = clean(el.value)
    })
    document.querySelectorAll<HTMLElement>('[title]').forEach((el) => el.setAttribute('title', clean(el.title)))
    document.querySelectorAll<HTMLImageElement>('img[src*="avatars"], img[src*="githubusercontent"]').forEach((img) => {
      img.style.visibility = 'hidden'
    })
    document.title = clean(document.title)
  }, extraWords)
}

/** Waits for the page to settle, covers sensitive data and saves <name>.png. */
async function shot(page: Page, name: string, fullPage = true) {
  await page.waitForLoadState('networkidle').catch(() => undefined)
  await expect(page.getByRole('status').filter({ hasText: /^Loading/ })).toHaveCount(0)
  await page.waitForTimeout(600) // animations (fade-in, the bell)
  await redact(page)
  const file = path.join(outDir, `${name}.png`)
  if (!fullPage) {
    await page.screenshot({ path: file, animations: 'disabled' })
    return
  }
  // A full-page shot would cut the fixed sidebar at the viewport's height:
  // make the viewport as tall as the page instead.
  const size = page.viewportSize()!
  const height = await page.evaluate(() => document.documentElement.scrollHeight)
  await page.setViewportSize({ width: size.width, height: Math.max(size.height, height) })
  await page.screenshot({ path: file, animations: 'disabled' })
  await page.setViewportSize(size)
}

test.describe('signed out', () => {
  test.use({ storageState: { cookies: [], origins: [] } })
  test('login', async ({ page }) => {
    await page.goto('/')
    await shot(page, '01-login', false)
  })
})

test('dashboard', async ({ page }) => {
  await page.goto('/dashboard')
  await shot(page, '02-dashboard')
})
