import { expect, test } from '@playwright/test'
import { firstProject, present, watchErrors } from './helpers'

test('an operation has its own page, reached from the list', async ({ page }) => {
  const errors = watchErrors(page)
  await page.goto(`${await firstProject(page)}/operations`)
  const row = page.locator('main button[aria-expanded]').first()
  test.skip(!(await present(row)), 'the project has no operations')
  await row.click()
  await page.getByRole('link', { name: 'Open operation' }).click()
  await expect(page).toHaveURL(/\/operations\/[0-9a-f-]{36}$/)
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(/^(plan|apply|destroy) · /i)
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Output' })).toBeVisible()
  errors.expectNone()
})

test.describe('without a session', () => {
  test.use({ storageState: { cookies: [], origins: [] } })

  test('a link to a page comes back to it after signing in', async ({ page }) => {
    const target = '/integrations?tab=cloud'
    await page.goto(target)
    await page.getByRole('button', { name: 'Sign in with Email' }).click()
    await page.getByLabel('Email').fill(process.env.E2E_EMAIL!)
    await page.getByLabel('Password').fill(process.env.E2E_PASSWORD!)
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(page).toHaveURL(new RegExp(target.replace('?', '\\?') + '$'))
  })
})
