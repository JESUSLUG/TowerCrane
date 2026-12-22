/**
 * The page someone opened without a session (e.g. a link in a pull request),
 * to go there after signing in. Kept in this tab: signing in with GitHub
 * leaves the site and comes back.
 */
const KEY = 'return_to'

export function rememberPage(path: string) {
  try {
    sessionStorage.setItem(KEY, path)
  } catch {
    /* storage unavailable: they land on the dashboard */
  }
}

export function forgetPage() {
  try {
    sessionStorage.removeItem(KEY)
  } catch {
    /* nothing was kept */
  }
}

/** Where to go after signing in. */
export function pageAfterSignIn(): string {
  try {
    return sessionStorage.getItem(KEY) || '/dashboard'
  } catch {
    return '/dashboard'
  }
}
