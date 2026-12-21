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

/** A text file as numbered lines, lightly highlighted by its name. */
export function CodeView({ text, path }: { text: string; path: string }) {
  const lang = languageOf(path)
  const frag = useMemo(() => renderCode(text, lang), [text, lang])
  const ref = useMounted(frag)
  return <pre ref={ref} className="sh-code" data-component="CodeView" data-lang={lang || 'text'} tabIndex={0} aria-label={`${path}, ${text.split('\n').length} lines`} />
}
