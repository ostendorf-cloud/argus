import { describe, expect, it } from 'vitest'
import { HEADING_PREFIX, renderDocument, renderMarkdown, slugify } from './markdown'

function parse(html: string): DocumentFragment {
  const template = document.createElement('template')
  template.innerHTML = html
  return template.content
}

describe('slugify', () => {
  it.each([
    ['Usage and budget', 'usage-and-budget'],
    ['  Pre-checks in code!  ', 'pre-checks-in-code'],
    ['Größe & Übersicht', 'größe-übersicht'],
    ['1. The scheduler is code', '1-the-scheduler-is-code'],
    ['"><img src=x onerror=alert(1)>', 'img-src-x-onerror-alert-1'],
    ['???', ''],
  ])('%s becomes %s', (text, slug) => {
    expect(slugify(text)).toBe(slug)
  })

  it('never returns anything but letters, digits and hyphens', () => {
    const slug = slugify(`a"b'c<d>e&f g/h\\i=j\`k\u0000l`)
    expect(slug).toMatch(/^[\p{L}\p{N}-]*$/u)
  })
})

describe('renderDocument', () => {
  it('builds the table of contents from the headings, in order and with their level', () => {
    const { toc } = renderDocument('# Title\n\ntext\n\n## Goal\n\n### Detail\n\n#### Deep\n\n##### Too deep\n\n## End\n')
    expect(toc).toEqual([
      { id: 'doc-title', text: 'Title', level: 1 },
      { id: 'doc-goal', text: 'Goal', level: 2 },
      { id: 'doc-detail', text: 'Detail', level: 3 },
      { id: 'doc-deep', text: 'Deep', level: 4 },
      { id: 'doc-end', text: 'End', level: 2 },
    ])
  })

  it('puts the ids on the headings, so the contents can link to them', () => {
    const { html, toc } = renderDocument('## Goal\n\n## Usage and budget\n')
    const content = parse(html)
    for (const entry of toc) {
      const heading = content.querySelector(`[id="${entry.id}"]`)
      expect(heading?.tagName).toBe('H2')
      expect(heading?.textContent).toBe(entry.text)
    }
  })

  it('keeps equal headings apart', () => {
    const { toc } = renderDocument('## Pipeline\n\n## Pipeline\n\n## Pipeline\n')
    expect(toc.map((entry) => entry.id)).toEqual(['doc-pipeline', 'doc-pipeline-2', 'doc-pipeline-3'])
  })

  it('uses the plain text of a heading with inline markup', () => {
    const { toc, html } = renderDocument('## The `argus` **command**\n')
    expect(toc[0]).toEqual({ id: 'doc-the-argus-command', text: 'The argus command', level: 2 })
    expect(parse(html).querySelector('h2 code')?.textContent).toBe('argus')
  })

  it('gives a heading without letters a fallback id', () => {
    const { toc } = renderDocument('## ???\n\n## !!!\n')
    expect(toc.map((entry) => entry.id)).toEqual(['doc-section', 'doc-section-2'])
  })

  it('cannot be made to inject markup through a heading', () => {
    const source = [
      '## "><img src=x onerror=alert(1)>',
      '',
      '## <script>alert(1)</script>Real',
      '',
      '## a" onmouseover="alert(1)',
      '',
    ].join('\n')
    const { html, toc } = renderDocument(source)
    const content = parse(html)

    expect(content.querySelector('script, img')).toBeNull()
    for (const element of content.querySelectorAll('*')) {
      for (const attribute of element.getAttributeNames()) {
        expect(attribute.startsWith('on'), `${element.tagName} ${attribute}`).toBe(false)
      }
    }
    for (const entry of toc) {
      expect(entry.id).toMatch(/^doc-[\p{L}\p{N}-]+$/u)
      // The id is found again as an attribute value, so it did not break out of it.
      expect(content.querySelector(`[id="${entry.id}"]`)).not.toBeNull()
    }
    expect(html).not.toContain('onerror=')
    expect(html).not.toContain('<script')
  })

  it('drops ids, names, classes and styles the source brings along', () => {
    const { html, toc } = renderDocument(
      '<h2 id="content" name="x" class="page-header" style="color:red">Own id</h2>\n\n<p id="account-panel" style="position:fixed">text</p>\n',
    )
    const content = parse(html)
    expect(toc).toEqual([{ id: 'doc-own-id', text: 'Own id', level: 2 }])
    expect(content.querySelector('#content')).toBeNull()
    expect(content.querySelector('#account-panel')).toBeNull()
    expect(content.querySelector('[style], [class], [name]')).toBeNull()
    // Every id in the document is one of ours.
    for (const element of content.querySelectorAll('[id]')) {
      expect(element.id.startsWith(HEADING_PREFIX)).toBe(true)
    }
  })

  it('returns nothing for an empty document', () => {
    expect(renderDocument('')).toEqual({ html: '', toc: [] })
  })
})

describe('renderMarkdown', () => {
  it('renders tables, lists, code and quotes', () => {
    const content = parse(renderMarkdown('| a | b |\n|---|---|\n| 1 | 2 |\n\n- x\n\n> q\n\n```sh\nls\n```\n'))
    expect(content.querySelector('table td')?.textContent).toBe('1')
    expect(content.querySelector('ul li')?.textContent).toBe('x')
    expect(content.querySelector('blockquote')?.textContent?.trim()).toBe('q')
    expect(content.querySelector('pre code')?.textContent).toBe('ls\n')
  })

  it('strips scripts, images, forms and inline styles', () => {
    const html = renderMarkdown(
      '<script>alert(1)</script><img src="https://example.org/x.png"><form><input></form><p style="color:red">ok</p>',
    )
    expect(html).not.toMatch(/<script|<img|<form|<input|style=/)
    expect(html).toContain('ok')
  })

  it('strips media elements that would load a remote file', () => {
    const html = renderMarkdown(
      '<video src="https://example.org/a.mp4" poster="https://example.org/p.png"><source src="https://example.org/a.webm"></video>' +
        '<audio src="https://example.org/a.mp3"></audio><picture><source srcset="https://example.org/a.png"></picture><p>ok</p>',
    )
    expect(html).not.toMatch(/<video|<audio|<source|<track|<picture|poster=|srcset=|https:\/\/example\.org\/[ap]\./)
    expect(html).toContain('ok')
  })

  it('opens links in a new tab without a handle on the app', () => {
    const link = parse(renderMarkdown('[x](https://example.org)')).querySelector('a')
    expect(link?.getAttribute('target')).toBe('_blank')
    expect(link?.getAttribute('rel')).toBe('noopener noreferrer')
  })

  it('refuses a javascript link', () => {
    const link = parse(renderMarkdown('[x](javascript:alert(1))')).querySelector('a')
    expect(link?.getAttribute('href') ?? '').not.toContain('javascript')
  })
})
