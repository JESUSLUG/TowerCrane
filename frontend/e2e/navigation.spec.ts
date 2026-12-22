import { expect, test } from '@playwright/test'
import { firstProject, watchErrors } from './helpers'

test('an unknown operation says so and leads back to the list', async ({ page }) => {
  const project = await firstProject(page)
  await page.goto(`${project}/operations/00000000-0000-0000-0000-000000000000`)
  await expect(page.getByText('Operation not available')).toBeVisible()
  await page.getByRole('link', { name: "See the project's operations" }).click()
  await expect(page).toHaveURL(new RegExp(`${project}/operations$`))
})

test('main pages load without errors and set the tab title', async ({ page }) => {
  const errors = watchErrors(page)
  const pages: [string, RegExp][] = [
    ['/dashboard', /Dashboard · TowerCrane/],
    ['/projects', /Projects · TowerCrane/],
    ['/repositories', /Repositories · TowerCrane/],
    ['/team', /Team · TowerCrane/],
    ['/integrations', /Integrations · TowerCrane/],
  ]
  for (const [path, title] of pages) {
    await page.goto(path)
    await expect(page).toHaveTitle(title)
  }
  await page.goto(await firstProject(page))
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  errors.expectNone()
})

test('the dashboard greets users without a name', async ({ page }) => {
  await page.goto('/dashboard')
  await expect(page.getByRole('heading', { level: 1 })).not.toHaveText(/Welcome back,\s*$/)
})
