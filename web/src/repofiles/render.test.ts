import { renderCode, renderMarkdown, splitLines } from './render'

const href = (p: string) => `#/repos/app/files/${p}`

function md(text: string, path = 'docs/guide.md'): HTMLElement {
  const box = document.createElement('div')
  box.append(renderMarkdown(text, { path, href }))
  return box
}

describe('renderMarkdown: GitHub-style markdown', () => {
  it('renders tables, task lists, fenced code with highlighting, and autolinks', () => {
    const box = md(
      [
        '| a | b |',
        '|---|---|',
        '| 1 | 2 |',
        '',
        '- [ ] open',
        '- [x] done',
        '',
        '```go',
        'func main() {}',
        '```',
        '',
        'See https://example.com/x for more.',
      ].join('\n'),
    )
    expect(box.querySelectorAll('table td')).toHaveLength(2)
    const boxes = box.querySelectorAll('li > input[type="checkbox"]')
    expect(boxes).toHaveLength(2)
    expect((boxes[0] as HTMLInputElement).checked).toBe(false)
    expect((boxes[1] as HTMLInputElement).checked).toBe(true)
    expect([...boxes].every((b) => b.hasAttribute('disabled'))).toBe(true)
    expect(box.querySelector('li')?.textContent).toBe('open')
    const code = box.querySelector('pre code')
    expect(code?.className).toBe('sh-lang-go')
    expect(code?.querySelector('.sh-hl-keyword')?.textContent).toBe('func')
    const auto = box.querySelector('a[href="https://example.com/x"]')
    expect(auto).not.toBeNull()
  })

  it('gives headings prefixed, unique anchors', () => {
    const box = md('# Getting started\n\n## Setup\n\n## Setup')
    expect([...box.querySelectorAll('h1, h2')].map((h) => h.id)).toEqual(['user-content-getting-started', 'user-content-setup', 'user-content-setup-1'])
  })
})

describe('renderMarkdown: sanitizing', () => {
  it('drops scripts, handlers, styles, frames, forms and javascript links', () => {
    const box = md(
      [
        '<script>alert(1)</script>',
        '<p onclick="alert(2)" style="color: red" class="sh-btn evil" id="root" data-component="Board">hi</p>',
        '<iframe src="https://example.com"></iframe>',
        '<form action="/x"><input name="q"><button>go</button></form>',
        '<style>body { display: none }</style>',
        '[click](javascript:alert(3))',
        '<a href="javascript:alert(4)">raw</a>',
        '<img src="x.png" onerror="alert(5)">',
      ].join('\n\n'),
    )
    const html = box.innerHTML
    expect(html).not.toMatch(/<script|onclick=|onerror=|<iframe|<form|<style|<button|alert\(1\)|alert\(2\)/i)
    // markdown-it leaves a javascript: link as text; the raw one loses its href.
    expect(box.querySelector('a[href^="javascript"]')).toBeNull()
    const p = box.querySelector('p') as HTMLElement
    expect(p.getAttribute('style')).toBeNull()
    expect(p.getAttribute('class')).toBeNull()
    expect(p.getAttribute('id')).toBeNull()
    expect(p.dataset.component).toBeUndefined()
    expect(box.querySelector('input')).toBeNull()
    for (const a of box.querySelectorAll('a')) expect(a.getAttribute('href') ?? '').not.toMatch(/javascript/i)
  })

  it('keeps safe HTML a readme uses', () => {
    const box = md('<details><summary>More</summary>\n\nHidden **text**\n\n</details>\n\n<kbd>Ctrl</kbd>')
    expect(box.querySelector('details summary')?.textContent).toBe('More')
    expect(box.querySelector('details strong')?.textContent).toBe('text')
    expect(box.querySelector('kbd')?.textContent).toBe('Ctrl')
  })
})

describe('renderMarkdown: links', () => {
  it('points relative links into the viewer, resolved against the file', () => {
    const box = md('[a](setup.md) [b](../README.md) [c](/LICENSE) [d](sub/) [e](other.md#install)')
    const hrefs = [...box.querySelectorAll('a')].map((a) => a.getAttribute('href'))
    expect(hrefs).toEqual([href('docs/setup.md'), href('README.md'), href('LICENSE'), href('docs/sub/'), href('docs/other.md')])
    expect((box.querySelectorAll('a')[4] as HTMLAnchorElement).dataset.anchor).toBe('user-content-install')
  })

  it('opens external links apart from the app, and keeps mailto in place', () => {
    const box = md('[x](https://example.com) [m](mailto:a@example.com)')
    const [x, m] = box.querySelectorAll('a')
    expect(x?.getAttribute('target')).toBe('_blank')
    expect(x?.getAttribute('rel')).toBe('noopener noreferrer')
    expect(m?.getAttribute('target')).toBeNull()
    expect(m?.getAttribute('rel')).toBe('noopener noreferrer')
  })

  it('makes a fragment a link to the same file that names the heading', () => {
    const box = md('[top](#Getting-Started)')
    const a = box.querySelector('a') as HTMLAnchorElement
    expect(a.getAttribute('href')).toBe(href('docs/guide.md'))
    expect(a.dataset.anchor).toBe('user-content-getting-started')
  })

  it('leaves a link that climbs out of the repo without a target', () => {
    const box = md('[out](../../etc/passwd)')
    const a = box.querySelector('a') as HTMLAnchorElement
    expect(a.hasAttribute('href')).toBe(false)
    expect(a.title).toMatch(/outside the repo/)
  })

  it('never lets a repo link reach an app route', () => {
    const box = md('<a href="#/settings">s</a>')
    expect(box.querySelector('a')?.getAttribute('href')).toBe(href('docs/guide.md'))
  })
})

describe('renderMarkdown: images', () => {
  it('shows a repo image as a link to the file, saying why it is not shown', () => {
    const box = md('![diagram](img/flow.png)')
    expect(box.querySelector('img')).toBeNull()
    const a = box.querySelector('a.sh-md-image') as HTMLAnchorElement
    expect(a.getAttribute('href')).toBe(href('docs/img/flow.png'))
    expect(a.textContent).toMatch(/diagram.*not shown: Shepherd reads only text files/)
  })

  it('does not load a remote image', () => {
    const box = md('![badge](https://ci.example.com/badge.png)')
    expect(box.querySelector('img')).toBeNull()
    const a = box.querySelector('a.sh-md-image') as HTMLAnchorElement
    expect(a.getAttribute('href')).toBe('https://ci.example.com/badge.png')
    expect(a.getAttribute('rel')).toBe('noopener noreferrer')
    expect(a.textContent).toMatch(/not loaded/)
  })

  it('marks an SVG of the repo to be read as text, and keeps a data image', () => {
    const box = md('![logo](../logo.svg)\n\n![dot](data:image/png;base64,iVBORw0KGgo=)')
    const [svg, dot] = box.querySelectorAll('img')
    expect(svg?.dataset.repoImage).toBe('logo.svg')
    expect(svg?.hasAttribute('src')).toBe(false)
    expect(dot?.getAttribute('src')).toMatch(/^data:image\/png/)
  })
})

describe('renderCode', () => {
  it('numbers each line and keeps a multi-line comment styled on every line', () => {
    const box = document.createElement('pre')
    box.append(renderCode('/* one\n two */\nconst a = 1\n', 'javascript'))
    const lines = box.querySelectorAll('.sh-hl-line')
    expect(lines).toHaveLength(3)
    expect(lines[0]?.querySelector('.sh-hl-comment')?.textContent).toBe('/* one')
    expect(lines[1]?.querySelector('.sh-hl-comment')?.textContent).toBe(' two */')
    expect(lines[2]?.querySelector('.sh-hl-keyword')?.textContent).toBe('const')
    expect(box.textContent).toBe('/* one\n two */\nconst a = 1')
  })

  it('escapes plain text and never parses it as markup', () => {
    const box = document.createElement('pre')
    box.append(renderCode('<img src=x onerror=alert(1)>\n<b>bold</b>', ''))
    expect(box.querySelector('img, b')).toBeNull()
    expect(box.textContent).toBe('<img src=x onerror=alert(1)>\n<b>bold</b>')
  })

  it('splits highlighted HTML at newlines, reopening the spans', () => {
    expect(splitLines('<span class="a">x\ny</span>z')).toEqual(['<span class="a">x</span>', '<span class="a">y</span>z'])
  })
})
