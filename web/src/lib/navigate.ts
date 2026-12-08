/** A full page navigation, for the routes the server answers with a redirect. Tests replace it. */
export function navigate(url: string): void {
  window.location.assign(url)
}

/** The path that brings the browser back here after a sign in with GitHub. */
export function signInAgainPath(): string {
  return `/auth/github/login?next=${encodeURIComponent(window.location.pathname)}`
}
