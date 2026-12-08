// Names of branches and commits. The rules are the ones of the server (internal/commitrules):
// a branch is `<type>/<slug>`, the type is a Conventional Commits type from a fixed list, and
// the slug is 3 to 50 characters of a-z, 0-9 and "-".

export const commitTypes = ['feat', 'fix', 'docs', 'refactor', 'test', 'chore', 'ci', 'build', 'perf', 'style'] as const

export type CommitType = (typeof commitTypes)[number]

export const minSlug = 3
export const maxSlug = 50

const slugPattern = /^[a-z0-9]+(-[a-z0-9]+)*$/

export function isCommitType(value: string): value is CommitType {
  return (commitTypes as readonly string[]).includes(value)
}

export function validSlug(slug: string): boolean {
  return slug.length >= minSlug && slug.length <= maxSlug && slugPattern.test(slug)
}

const transliteration: Record<string, string> = { ä: 'ae', ö: 'oe', ü: 'ue', ß: 'ss' }

/**
 * Turns a title into a branch slug: lower case words joined by "-", a-z and 0-9 only, at most
 * 50 characters, cut at a word end where it can. The result is empty when the title gives
 * fewer than 3 usable characters. The server derives the same slug.
 */
export function slugify(title: string): string {
  const text = title.replace(/[äöüßÄÖÜ]/g, (c) => transliteration[c.toLowerCase()] ?? c).toLowerCase()
  const slug = text
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
  return cutSlug(slug, maxSlug)
}

function cutSlug(slug: string, n: number): string {
  let cut = slug
  if (slug.length > n) {
    cut = slug.slice(0, n)
    if (slug[n] !== '-') {
      const at = cut.lastIndexOf('-')
      if (at >= minSlug) cut = cut.slice(0, at)
    }
    cut = cut.replace(/-+$/, '')
  }
  return cut.length < minSlug ? '' : cut
}

/** The branch name for a type and a slug, as the server builds it. */
export function branchName(type: string, slug: string): string {
  return `${type}/${slug}`
}
