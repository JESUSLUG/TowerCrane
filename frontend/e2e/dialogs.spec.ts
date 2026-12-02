import { expect, test } from '@playwright/test'
import { present } from './helpers'

test('deleting a cloud account asks to type its name, and Cancel keeps it', async ({ page }) => {
  await page.goto('/integrations?tab=cloud')
  const remove = page.getByRole('button', { name: /^Delete / }).first()
  test.skip(!(await present(remove)), 'no cloud accounts')
  const name = (await remove.getAttribute('aria-label'))!.replace(/^Delete /, '')
  await remove.click()
  const dialog = page.getByRole('dialog', { name: `Delete cloud account ${name}?` })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Delete account' })).toBeDisabled()
  await dialog.getByRole('textbox').fill('not-the-name')
  await expect(dialog.getByRole('button', { name: 'Delete account' })).toBeDisabled()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByText(name, { exact: true }).first()).toBeVisible()
})

test('Add AWS account opens a dialog with the form', async ({ page }) => {
  await page.goto('/integrations?tab=cloud')
  await page.getByRole('button', { name: 'Add AWS account' }).click()
  const dialog = page.getByRole('dialog', { name: 'Add AWS account' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByLabel('Name')).toBeFocused()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(dialog).toBeHidden()
})
