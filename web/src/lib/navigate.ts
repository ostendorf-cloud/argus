/** A full page navigation, for the routes the server answers with a redirect. Tests replace it. */
export function navigate(url: string): void {
  window.location.assign(url)
}

/**
 * The page the user came from, kept in the query "next" of the login. Only a path of this app
 * counts: anything else, a full address or the login itself, gives null.
 */
export function returnPath(value: unknown): string | null {
  if (typeof value !== 'string' || !value.startsWith('/') || value.startsWith('//') || value.includes('\\')) return null
  return /\/login(\/|\?|$)/.test(value) ? null : value
}

/** The path that brings the browser back here after a sign in with GitHub. */
export function signInAgainPath(): string {
  return `/auth/github/login?next=${encodeURIComponent(window.location.pathname)}`
}
