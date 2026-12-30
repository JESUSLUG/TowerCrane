import { expect, type Locator, type Page } from '@playwright/test'

/**
 * Fails the test on browser errors: console errors, uncaught exceptions and
 * API responses >= 500 (4xx can be expected, e.g. a validation).
 */
export function watchErrors(page: Page) {
  const errors: string[] = []
  page.on('console', (m) => m.type() === 'error' && errors.push(`[console] ${m.text()}`))
  page.on('pageerror', (e) => errors.push(`[pageerror] ${e.message}`))
  page.on('response', (r) => r.status() >= 500 && errors.push(`[http ${r.status()}] ${r.request().method()} ${r.url()}`))
  return {
    expectNone: () => expect(errors, errors.join('\n')).toEqual([]),
  }
}

/** The first project in Projects: its URL path (/projects/<id>). */
export async function firstProject(page: Page): Promise<string> {
  await page.goto('/projects')
  const card = page.locator('main a[href^="/projects/"]').first()
  await expect(card, 'there must be at least one project').toBeVisible()
  return (await card.getAttribute('href'))!
}

/** The button of a project's alerts. */
export const alertsBell = (page: Page) => page.getByRole('button', { name: /alert/i })

/** The text of the newest toast. */
export async function lastToast(page: Page) {
  const toast = page.locator('[aria-live="polite"]').getByRole('status').or(page.locator('[aria-live="polite"]').getByRole('alert')).last()
  await expect(toast).toBeVisible()
  return toast
}

/** Whether something shows up within a few seconds (count() alone doesn't wait for the page to load). */
export async function present(locator: Locator, timeout = 10000): Promise<boolean> {
  return locator
    .first()
    .waitFor({ state: 'visible', timeout })
    .then(() => true)
    .catch(() => false)
}
