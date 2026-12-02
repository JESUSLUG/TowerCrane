import { expect, test as setup } from '@playwright/test'

/** Signs in once with email and password and saves the session for every test. */
setup('sign in as admin', async ({ page }) => {
  const email = process.env.E2E_EMAIL
  const password = process.env.E2E_PASSWORD
  if (!email || !password) throw new Error('Set E2E_EMAIL and E2E_PASSWORD (an admin that signs in with email)')

  await page.goto('/')
  await page.getByRole('button', { name: 'Sign in with Email' }).click()
  await page.getByLabel('Email').fill(email)
  await page.getByLabel('Password').fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page).toHaveURL(/\/dashboard/)
  await page.context().storageState({ path: 'e2e/.auth/admin.json' })
})
