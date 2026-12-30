import { expect, test, type Page } from '@playwright/test'

/**
 * What a person does, up to AWS: approve a plan, run a Job and destroy it.
 * It really applies, so it only runs with the TowerCrane of
 * backend/e2e/run.sh, which uses Floci (a local AWS emulator).
 */
const floci = process.env.E2E_FLOCI
test.skip(!floci, 'only with backend/e2e/run.sh web')
test.setTimeout(120_000)

/** The HTTP status of a Lambda function in AWS: 200, or 404 when it doesn't exist. */
const lambda = async (page: Page, name: string) =>
  (await page.request.get(`${floci}/2015-03-31/functions/${name}/configuration`)).status()

const openProject = async (page: Page, name: string) => {
  await page.goto('/projects')
  await page.locator('main a[href^="/projects/"]').filter({ hasText: `e2e/${name}` }).first().click()
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(name)
}

test('saying yes applies the plan, and then the next group waits', async ({ page }) => {
  await openProject(page, 'groups')
  const project = page.url()
  await page.goto(`${project}/apps/lambda%40sandbox`)
  await expect(page.getByText('Waiting for your yes')).toBeVisible()
  expect(await lambda(page, 'e2e-groups-sandbox')).toBe(404)
  await page.getByRole('button', { name: 'Yes, apply' }).click()
  await expect.poll(() => lambda(page, 'e2e-groups-sandbox'), { timeout: 90_000 }).toBe(200)

  await page.goto(`${project}/apps/lambda%40prod`)
  await expect(page.getByText('Waiting for your yes')).toBeVisible({ timeout: 60_000 })
  await page.getByRole('button', { name: 'Discard' }).click()
  await expect(page.getByText('Waiting for your yes')).toBeHidden()
  expect(await lambda(page, 'e2e-groups-prod')).toBe(404)
})

test('a Job is run and destroyed by hand', async ({ page }) => {
  await openProject(page, 'job')
  await page.goto(`${page.url()}/groups/tools`)
  await page.getByRole('button', { name: 'Run now' }).click()
  const destroy = page.getByRole('button', { name: 'Destroy now' })
  await expect(destroy).toBeEnabled({ timeout: 90_000 })
  expect(await lambda(page, 'e2e-job-tools')).toBe(200)

  await destroy.click()
  await page.getByRole('dialog', { name: 'Destroy job nightly now?' }).getByRole('button', { name: 'Destroy now' }).click()
  await expect.poll(() => lambda(page, 'e2e-job-tools'), { timeout: 90_000 }).toBe(404)
  await expect(destroy).toBeDisabled()
})
