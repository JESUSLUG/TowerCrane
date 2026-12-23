import { useState } from 'react'
import { KeyRound } from 'lucide-react'
import { Layout } from '../components/Layout'
import { Button } from '../components/ui/Button'
import { EmptyState } from '../components/ui/EmptyState'
import { useDocumentTitle } from '../hooks/useDocumentTitle'
import { useAuthStore } from '../store/authStore'

/** Shown instead of every page to someone who signed in but has no permission yet. */
export function NoAccessPage() {
  useDocumentTitle('No permissions yet')
  const { user, fetchCurrentUser } = useAuthStore()
  const [checking, setChecking] = useState(false)

  const check = async () => {
    setChecking(true)
    await fetchCurrentUser()
    setChecking(false)
  }

  return (
    <Layout>
      <EmptyState
        icon={KeyRound}
        title="You don't have permissions yet"
        description={
          <>
            You are signed in as <span className="font-semibold text-ink">{user?.github_login ? `@${user.github_login}` : user?.email}</span>. Ask
            a TowerCrane admin to give you a role on the projects you work with.
            {user?.github_login && (
              <span className="mt-3 block">
                Does your GitHub team already have one? Your organization may not have approved TowerCrane yet: check{' '}
                <a href="https://github.com/settings/applications" target="_blank" rel="noreferrer" className="text-primary hover:underline">
                  its organization access in GitHub
                </a>
                , then sign in again.
              </span>
            )}
          </>
        }
        action={
          <Button onClick={check} loading={checking}>
            Check again
          </Button>
        }
      />
    </Layout>
  )
}
