import { expect, test } from '@playwright/test'
import { alertsBell, firstProject, lastToast, present, watchErrors } from './helpers'

test.describe('project page', () => {
  let project: string
  test.beforeEach(async ({ page }) => {
    project = await firstProject(page)
    await page.goto(project)
  })

  test('the alerts bell opens and closes (Esc returns focus, click outside)', async ({ page }) => {
    const errors = watchErrors(page)
    const bell = alertsBell(page)
    const panel = page.getByRole('dialog', { name: 'Project alerts' })
    await bell.click()
    await expect(panel).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(panel).toBeHidden()
    await expect(bell).toBeFocused()
    await bell.click()
    await page.mouse.click(700, 750)
    await expect(panel).toBeHidden()
    errors.expectNone()
  })

  test('Settings opens as a dialog and Esc closes it', async ({ page }) => {
    await page.getByRole('button', { name: 'Settings' }).click()
    const dialog = page.getByRole('dialog', { name: 'Project settings' })
    await expect(dialog).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
  })

  test('the project says which engine it uses, in the list and on its page', async ({ page }) => {
    await expect(page.locator('main')).toContainText(/engine: \w+/)
    await page.goto('/projects')
    await expect(page.locator('main a[href^="/projects/"]').first().getByLabel('Engine')).toBeVisible()
  })

  test('Refresh of the manifests answers with a toast', async ({ page }) => {
    await page.getByRole('button', { name: 'Refresh' }).click()
    const menu = page.getByRole('dialog', { name: 'Refresh' })
    await expect(menu.getByRole('checkbox', { name: /Manifests/ })).toBeChecked()
    await expect(menu.getByRole('checkbox', { name: /Apps of these groups/ })).not.toBeChecked()
    await menu.getByRole('button', { name: 'Refresh' }).click()
    await expect(menu).toBeHidden()
    await expect(await lastToast(page)).toContainText(/\([0-9a-f]{7}\)|failed/i)
  })

  test('Application tabs live in the URL and follow the arrow keys', async ({ page }) => {
    const groupLink = page.locator('a[href^="/projects/"][href*="/groups/"]').first()
    if (await present(groupLink, 5000)) {
      await groupLink.click()
    }
    const app = page.locator('a[href^="/projects/"][href*="/apps/"]').filter({ visible: true }).first()
    test.skip(!(await present(app)), 'the project has no Applications')
    await page.goto((await app.getAttribute('href'))!)
    const tabs = page.getByRole('tablist', { name: 'Application views' })
    await tabs.getByRole('tab', { name: /Logs/ }).focus()
    await page.keyboard.press('ArrowRight')
    await expect(page).toHaveURL(/tab=operations/)
    await page.reload()
    await expect(tabs.getByRole('tab', { selected: true })).toContainText('Operations')
    await page.keyboard.press('Home')
  })
})
