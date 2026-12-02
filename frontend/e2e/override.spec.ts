import { expect, test } from '@playwright/test'
import { firstProject, lastToast, present, watchErrors } from './helpers'

/**
 * The emergency cloud account switch of a group, end to end: validation,
 * switch, how it shows (group page, bell), and back to the manifest's
 * account. It changes real state for a moment, and always goes back.
 * No plan or apply is started.
 */
test('emergency account switch: validate, switch, show, go back', async ({ page }) => {
  const errors = watchErrors(page)
  const project = await firstProject(page)
  await page.goto(project)
  const groupLink = page.locator('a[href*="/groups/"]').last()
  test.skip(!(await present(groupLink)), 'the project has no groups')
  const groupPath = (await groupLink.getAttribute('href'))!
  const group = decodeURIComponent(groupPath.split('/groups/')[1])
  await page.goto(groupPath)

  const change = page.getByRole('button', { name: 'Change account' })
  test.skip(!(await present(change)), `${group} already has an override (or you aren't an admin)`)
  await change.click()
  const dialog = page.getByRole('dialog', { name: `Change the cloud account of ${group}` })
  const submit = dialog.getByRole('button', { name: 'Change account' })
  await expect(submit).toBeDisabled()

  // Wait for the accounts to load (the first option stops saying "Loading...").
  await expect(dialog.locator('select option').first()).not.toHaveText(/Loading/)
  const options = (await dialog.locator('select option').allInnerTexts()).slice(1)
  test.skip(options.length === 0, 'needs a second cloud account to switch to')
  const target = options[0].split(' · ')[0]
  await dialog.locator('select').selectOption({ index: 1 })
  await dialog.getByLabel('Why').fill('e2e: emergency switch test')
  await dialog.getByRole('textbox').last().fill('wrong')
  await expect(submit).toBeDisabled()
  await dialog.getByRole('textbox').last().fill(group)
  await expect(submit).toBeEnabled()

  const projectId = project.split('/projects/')[1]
  try {
    await submit.click()
    await expect(await lastToast(page)).toContainText(`now runs with ${target}`)
    await expect(page.getByText('Emergency override').first()).toBeVisible()
    await expect(page.getByText('e2e: emergency switch test')).toBeVisible()

    // It shows in the bell, which also offers the way back.
    await page.goto(project)
    await page.locator('button[aria-haspopup="dialog"]').click()
    const panel = page.getByRole('dialog', { name: 'Project alerts' })
    await expect(panel).toContainText(`${group} runs with ${target}`)
    await panel.getByRole('button', { name: /^Back to / }).click()
    await page.getByRole('dialog', { name: /^Back to / }).getByRole('button', { name: /^Use / }).click()
    await expect(await lastToast(page)).toContainText('is back on')

    await page.goto(groupPath)
    await expect(page.getByRole('button', { name: 'Change account' })).toBeVisible()
    await expect(page.getByText('Emergency override')).toHaveCount(0)
  } finally {
    // Whatever happened above, never leave the override behind (idempotent API call).
    await page.evaluate(
      async ([id, g]) => {
        await fetch(`/api/v1/projects/${id}/groups/${encodeURIComponent(g)}/cloud-account`, {
          method: 'DELETE',
          headers: { Authorization: `Bearer ${localStorage.getItem('auth_token')}` },
        })
      },
      [projectId, group]
    )
  }
  errors.expectNone()
})
