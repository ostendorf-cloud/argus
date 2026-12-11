import DOMPurify from 'dompurify'
import { marked } from 'marked'

/**
 * Renders Markdown to HTML that is safe to put into the page. Raw HTML in the source is
 * sanitised. id, name, class and style are stripped, so text from an agent or an outside
 * author can neither restyle the page nor shadow an element the app looks up by id.
 */
export function renderMarkdown(source: string): string {
  const html = marked.parse(source, { async: false, gfm: true, breaks: false })
  return DOMPurify.sanitize(html, {
    USE_PROFILES: { html: true },
    // Elements that load a remote file when the page shows them are out, so a text cannot
    // make the browser fetch an address.
    FORBID_TAGS: ['style', 'form', 'input', 'button', 'textarea', 'select', 'img', 'audio', 'video', 'source', 'track', 'picture'],
    FORBID_ATTR: ['style', 'id', 'name', 'class', 'poster', 'srcset'],
  })
}

// A link in owner or agent text never keeps a handle on the app window.
DOMPurify.addHook('afterSanitizeAttributes', (node) => {
  if (node.tagName === 'A') {
    node.setAttribute('target', '_blank')
    node.setAttribute('rel', 'noopener noreferrer')
  }
})

export interface TocEntry {
  id: string
  text: string
  /** 1 to 4, as in h1 to h4. */
  level: number
}

export interface RenderedDocument {
  html: string
  toc: TocEntry[]
}

/**
 * A heading text as an id: lower case letters and digits of any script, joined by
 * hyphens. Everything else is dropped, so the id can carry no markup.
 */
export function slugify(text: string): string {
  return text
    .normalize('NFKC')
    .toLowerCase()
    .replace(/[^\p{L}\p{N}]+/gu, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 80)
}

/** The prefix keeps a heading id apart from every id of the app itself. */
export const HEADING_PREFIX = 'doc-'

/**
 * Renders a document for reading: sanitised HTML whose headings carry ids, and the table
 * of contents built from them. The ids are added after the sanitiser ran, from the plain
 * text of each heading, and are unique within the document.
 */
export function renderDocument(source: string): RenderedDocument {
  const template = document.createElement('template')
  template.innerHTML = renderMarkdown(source)

  const toc: TocEntry[] = []
  const used = new Map<string, number>()
  for (const heading of template.content.querySelectorAll('h1, h2, h3, h4')) {
    const text = (heading.textContent ?? '').trim()
    if (text === '') continue
    const base = slugify(text) || 'section'
    const seen = used.get(base) ?? 0
    used.set(base, seen + 1)
    const id = `${HEADING_PREFIX}${base}${seen === 0 ? '' : `-${seen + 1}`}`
    heading.setAttribute('id', id)
    toc.push({ id, text, level: Number(heading.tagName.slice(1)) })
  }
  return { html: template.innerHTML, toc }
}
