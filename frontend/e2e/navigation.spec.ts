import { expect, test } from '@playwright/test'
import { firstProject, watchErrors } from './helpers'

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
