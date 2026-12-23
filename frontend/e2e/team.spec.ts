import { expect, test } from '@playwright/test'

test('inviting someone asks where the role applies, and Cancel invites nobody', async ({ page }) => {
  await page.goto('/team')
  await page.getByRole('button', { name: 'Invite someone' }).click()
  const dialog = page.getByRole('dialog', { name: 'Invite someone' })
  const where = dialog.getByRole('combobox', { name: /^Where/ })
  await dialog.getByLabel('Email').fill('e2e-nobody@example.com')
  await dialog.getByRole('button', { name: 'Create invite link' }).click()
  await expect(dialog).toBeVisible() // no place chosen yet
  await expect(where).toBeVisible()
  await dialog.getByLabel('Role').selectOption('admin') // always everywhere
  await expect(where).toBeHidden()
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByText('e2e-nobody@example.com')).toBeHidden()
})
