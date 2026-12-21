// The rendered views of a file: markdown and numbered code. Each puts a sanitized node tree
// from render.ts into the page; nothing from a repo is set as HTML text.
import { useEffect, useLayoutEffect, useMemo, useRef, type MouseEvent } from 'react'
import { renderCode, renderMarkdown } from './render'
import { languageOf } from './paths'

/** Reads an SVG file of the repo as text, for a markdown image. */
export type ReadSvg = (path: string) => Promise<string>

function useMounted(frag: DocumentFragment) {
  const ref = useRef<HTMLDivElement & HTMLPreElement>(null)
  useLayoutEffect(() => {
    ref.current?.replaceChildren(frag.cloneNode(true))
  }, [frag])
  return ref
}

/** Scrolls to the heading a same-page link names. Other links navigate as links do. */
function followAnchor(e: MouseEvent<HTMLElement>, root: HTMLElement | null) {
  if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return
  const a = (e.target as HTMLElement).closest?.('a[data-anchor]')
  if (!(a instanceof HTMLAnchorElement) || !root) return
  if (a.getAttribute('href') !== window.location.hash) return
  e.preventDefault()
  const id = a.dataset.anchor ?? ''
  for (const h of root.querySelectorAll('[id]')) {
    if (h.id === id) {
      h.scrollIntoView?.({ block: 'start' })
      return
    }
  }
}

/**
 * A markdown file rendered: `href` is the app's address for a repo path (links between files
 * stay in the viewer), `path` the file's own path, `readSvg` how an SVG image is read.
 */
export function MarkdownView({ text, path, href, readSvg }: { text: string; path: string; href: (path: string) => string; readSvg?: ReadSvg }) {
  const frag = useMemo(() => renderMarkdown(text, { path, href }), [text, path, href])
  return <MarkdownFrag frag={frag} readSvg={readSvg} />
}

/** A heading of a rendered document, for its outline. */
export interface OutlineItem {
  id: string
  text: string
  level: number
}

/** The h1 to h3 headings of a rendered document that have an anchor. */
export function outlineOf(frag: DocumentFragment): OutlineItem[] {
  return [...frag.querySelectorAll('h1[id], h2[id], h3[id]')].map((h) => ({ id: h.id, text: h.textContent ?? '', level: Number(h.tagName.slice(1)) }))
}

/** Scrolls the page to a rendered heading by its id. */
export function scrollToHeading(id: string) {
  for (const h of document.querySelectorAll('[data-component="MarkdownView"] [id]')) {
    if (h.id === id) {
      h.scrollIntoView?.({ block: 'start' })
      return
    }
  }
}

/** A rendered markdown fragment put into the page, with its SVG images read. */
export function MarkdownFrag({ frag, readSvg }: { frag: DocumentFragment; readSvg?: ReadSvg }) {
  const ref = useMounted(frag)
  useEffect(() => {
    const root = ref.current
    if (!root || !readSvg) return
    let live = true
    for (const img of root.querySelectorAll<HTMLImageElement>('img[data-repo-image]')) {
      const p = img.dataset.repoImage ?? ''
      readSvg(p).then(
        (svg) => {
          if (live) img.src = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`
        },
        () => {
          if (!live) return
          img.replaceWith(Object.assign(document.createElement('span'), { className: 'sh-md-image-why', textContent: `▤ ${img.alt || p} (could not be read)` }))
        },
      )
    }
    return () => {
      live = false
    }
  }, [frag, readSvg, ref])
  return <div ref={ref} className="sh-md" data-component="MarkdownView" onClick={(e) => followAnchor(e, ref.current)} />
}

/** The lines a file view marks, from an address's `L` ("12" or "12-20"), or null. */
export function lineRange(l?: string): [number, number] | null {
  const m = /^(\d+)(?:-(\d+))?$/.exec(l ?? '')
  if (!m) return null
  const a = Number(m[1])
  const b = m[2] ? Number(m[2]) : a
  return a > 0 && b > 0 ? [Math.min(a, b), Math.max(a, b)] : null
}

/**
 * Numbers each line of rendered code with a link to it: `.sh-hl-line` becomes a row of the
 * number (`.sh-hl-n`, a link when `lineHref` is given) and the text (`.sh-hl-text`). The
 * numbers are made here, never from the repo's content.
 */
function numbered(frag: DocumentFragment, lineHref?: (n: number) => string): DocumentFragment {
  const out = frag.cloneNode(true) as DocumentFragment
  let n = 0
  for (const node of [...out.childNodes]) {
    if (!(node instanceof HTMLElement) || !node.classList.contains('sh-hl-line')) {
      node.remove()
      continue
    }
    n++
    const text = document.createElement('span')
    text.className = 'sh-hl-text'
    text.append(...node.childNodes)
    // An empty line still takes its height, and copies as an empty line.
    text.append('\n')
    const num = document.createElement(lineHref ? 'a' : 'span')
    num.className = 'sh-hl-n'
    num.textContent = String(n)
    num.dataset.line = String(n)
    if (lineHref) num.setAttribute('href', lineHref(n))
    node.id = `L${n}`
    node.append(num, text)
  }
  return out
}

/**
 * A text file as numbered lines, lightly highlighted by its name. `lineHref` makes each
 * number a link to its line; `marked` lines are washed and the first scrolled into view;
 * `wrap` wraps long lines instead of scrolling them.
 */
export function CodeView({ text, path, lineHref, marked, wrap = false }: { text: string; path: string; lineHref?: (n: number) => string; marked?: [number, number] | null; wrap?: boolean }) {
  const lang = languageOf(path)
  const frag = useMemo(() => numbered(renderCode(text, lang), lineHref), [text, lang, lineHref])
  const ref = useMounted(frag)
  const from = marked?.[0] ?? 0
  const to = marked?.[1] ?? 0
  useLayoutEffect(() => {
    const root = ref.current
    if (!root) return
    let first: Element | null = null
    for (const l of root.querySelectorAll('.sh-hl-line')) {
      const n = Number(l.id.slice(1))
      const on = n >= from && n <= to
      l.classList.toggle('is-marked', on)
      if (on && !first) first = l
    }
    first?.scrollIntoView?.({ block: 'center' })
  }, [frag, from, to, ref])
  const lines = text === '' ? 0 : text.replace(/\n$/, '').split('\n').length
  return (
    <pre
      ref={ref}
      className={`sh-code${wrap ? ' is-wrap' : ''}`}
      data-component="CodeView"
      data-lang={lang || 'text'}
      tabIndex={0}
      aria-label={`${path}, ${lines} lines`}
    />
  )
}
