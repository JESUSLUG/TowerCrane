import { execSync } from 'node:child_process'
import { expect, test } from '@playwright/test'
import { firstProject, lastToast, present } from './helpers'

/**
 * A real operation end to end in a docker sandbox (TOWERCRANE_RUNNER=docker):
 * the UI starts an EMERGENCY plan (never applied on its own: it waits for an
 * admin), the backend runs it in a throwaway container, and the test checks
 * that container's lock-down while it runs and that it is gone afterwards.
 * The plan is discarded at the end.
 *
 * It reads the real cloud account of the Application (a plan only reads),
 * so it only runs when asked:
 *
 *   E2E_SANDBOX=1 E2E_SANDBOX_APP='secrets@sandbox-us-east-1' npm run e2e -- sandbox
 *
 * E2E_SANDBOX_PROJECT=<project id> picks the project (default: the first one).
 *
 * Needs the docker CLI on the machine running the tests.
 */
const docker = (args: string) => execSync(`docker ${args}`, { encoding: 'utf8' }).trim()

test('a plan runs in a locked-down sandbox that is removed afterwards', async ({ page }) => {
  test.skip(!process.env.E2E_SANDBOX, 'set E2E_SANDBOX=1 to run a real plan in a docker sandbox')
  test.setTimeout(20 * 60_000) // init downloads the providers

  const project = process.env.E2E_SANDBOX_PROJECT ? `/projects/${process.env.E2E_SANDBOX_PROJECT}` : await firstProject(page)
  const app = process.env.E2E_SANDBOX_APP ?? 'secrets@sandbox-us-east-1'
  await page.goto(`${project}/apps/${encodeURIComponent(app)}?tab=operations`)

  const emergency = page.getByRole('checkbox')
  test.skip(!(await present(emergency)), 'needs an admin (emergency mode)')
  await emergency.check()
  await page.getByRole('button', { name: 'Plan', exact: true }).click()
  await expect(await lastToast(page)).toContainText('Plan started')

  // The log follows the new operation.
  const log = page.locator('pre').last()
  await expect(log).toContainText('Running in an isolated docker sandbox', { timeout: 120_000 })

  // While it runs: exactly one sandbox, locked down.
  let id = ''
  await expect.poll(() => (id = docker('ps -q --filter label=towercrane.runner=1')), { timeout: 60_000 }).not.toBe('')
  const inspect = JSON.parse(docker(`inspect ${id.split('\n')[0]}`))[0]
  expect(inspect.Config.User).toBe('10001:10001')
  expect(inspect.HostConfig.CapDrop).toContain('ALL')
  expect(inspect.HostConfig.SecurityOpt).toContain('no-new-privileges:true')
  expect(inspect.HostConfig.ReadonlyRootfs).toBe(true)
  expect(inspect.HostConfig.Privileged).toBe(false)
  expect(inspect.HostConfig.Memory).toBeGreaterThan(0)
  expect(inspect.HostConfig.PidsLimit).toBeGreaterThan(0)
  expect(Object.keys(inspect.NetworkSettings.Networks)).toEqual(['towercrane-runner'])
  expect(inspect.Mounts.some((m: { Source: string }) => m.Source === '/var/run/docker.sock')).toBe(false)
  const env: string[] = inspect.Config.Env
  expect(env.some((e) => /^(JWT_SECRET|DB_PASSWORD|GITHUB_|TOWERCRANE_ENCRYPTION_KEY)/.test(e))).toBe(false)

  // The plan ends (with or without changes) and the sandbox is removed.
  await expect(log).toContainText(/Plan: \d+ to add|No changes/, { timeout: 18 * 60_000 })
  await expect.poll(() => docker('ps -aq --filter label=towercrane.runner=1'), { timeout: 60_000 }).toBe('')

  // Discard the emergency plan if it is waiting for a yes.
  const discard = page.getByRole('button', { name: 'Discard' })
  if (await present(discard, 15_000)) {
    await discard.click()
    await expect(await lastToast(page)).toContainText('discarded')
  }
})
