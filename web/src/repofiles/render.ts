// Rendering a repo's files: markdown with markdown-it, code with highlight.js. Everything a
// repo holds is untrusted, so all of it passes DOMPurify, and the result is a node tree put
// into the page as it is, never parsed again from a string. Only the file pages import this
// module, so the three libraries load with them and never with the board.
import MarkdownIt from 'markdown-it'
import DOMPurify, { type Config } from 'dompurify'
import hljs from 'highlight.js/lib/core'
import bash from 'highlight.js/lib/languages/bash'
import css from 'highlight.js/lib/languages/css'
import diff from 'highlight.js/lib/languages/diff'
import dockerfile from 'highlight.js/lib/languages/dockerfile'
import go from 'highlight.js/lib/languages/go'
import ini from 'highlight.js/lib/languages/ini'
import javascript from 'highlight.js/lib/languages/javascript'
import json from 'highlight.js/lib/languages/json'
import makefile from 'highlight.js/lib/languages/makefile'
import markdown from 'highlight.js/lib/languages/markdown'
import python from 'highlight.js/lib/languages/python'
import sql from 'highlight.js/lib/languages/sql'
import typescript from 'highlight.js/lib/languages/typescript'
import xml from 'highlight.js/lib/languages/xml'
import yaml from 'highlight.js/lib/languages/yaml'
import { ANCHOR_PREFIX, fragmentOf, resolveRef, slug } from './paths'

for (const [name, lang] of Object.entries({ bash, css, diff, dockerfile, go, ini, javascript, json, makefile, markdown, python, sql, typescript, xml, yaml })) {
  hljs.registerLanguage(name, lang)
}
// The highlighter's classes carry the app's prefix, so the page styles them with its own tokens.
hljs.configure({ classPrefix: 'sh-hl-' })

/** The classes a rendered file may keep: the highlighter's and a code block's language. A repo's own classes are dropped. */
const KEPT_CLASS = /^sh-(hl|lang)-[\w-]+$/

function highlight(code: string, lang: string): string {
  if (!lang || !hljs.getLanguage(lang)) return ''
  try {
    return hljs.highlight(code, { language: lang, ignoreIllegals: true }).value
  } catch {
    return ''
  }
}

const md = new MarkdownIt({ html: true, linkify: true, langPrefix: 'sh-lang-', highlight: (code, lang) => highlight(code, lang.trim().split(/\s+/)[0] ?? '') })

// GFM task lists: "[ ]" or "[x]" opening a list item becomes a checkbox nobody can tick.
md.core.ruler.after('inline', 'sh-task-lists', (state) => {
  const t = state.tokens
  for (let i = 2; i < t.length; i++) {
    const inline = t[i]
    if (inline?.type !== 'inline' || t[i - 1]?.type !== 'paragraph_open' || t[i - 2]?.type !== 'list_item_open') continue
    const first = inline.children?.[0]
    const m = first?.type === 'text' ? /^\[([ xX])\][ \u00a0]/.exec(first.content) : null
    if (!first || !m) continue
    first.content = first.content.slice(m[0].length)
    const box = new state.Token('html_inline', '', 0)
    box.content = m[1] === ' ' ? '<input type="checkbox" disabled>' : '<input type="checkbox" checked disabled>'
    inline.children?.unshift(box)
  }
  return true
})

const purify = DOMPurify(window)
purify.addHook('uponSanitizeAttribute', (_node, data) => {
  if (data.attrName !== 'class') return
  const kept = data.attrValue.split(/\s+/).filter((c) => KEPT_CLASS.test(c))
  if (kept.length) data.attrValue = kept.join(' ')
  else data.keepAttr = false
})

const PURIFY: Config & { RETURN_DOM_FRAGMENT: true } = {
  RETURN_DOM_FRAGMENT: true,
  // A repo's data attributes could pose as the page's own (data-anchor, data-component).
  ALLOW_DATA_ATTR: false,
  // No styles, forms, frames, media or inline SVG; ids and names are the page's to give.
  FORBID_TAGS: ['style', 'form', 'button', 'textarea', 'select', 'option', 'iframe', 'frame', 'object', 'embed', 'video', 'audio', 'source', 'track', 'picture', 'svg', 'math', 'link', 'meta', 'base'],
  FORBID_ATTR: ['style', 'id', 'name', 'srcset', 'target', 'action', 'formaction', 'ping'],
}

/** Where links in a rendered file go: the page's address for a path in the same repo and ref. */
export interface LinkContext {
  /** The repo path of the file being rendered. */
  path: string
  /** The app's address for a repo path; a trailing "/" marks a directory. */
  href: (path: string) => string
}

const SAFE_SCHEME = /^(https?|mailto):/i
const IMAGE_DATA = /^data:image\/(png|gif|jpe?g|webp|svg\+xml)[;,]/i

/**
 * `text` as markdown, sanitized, with its links pointed inside the viewer, external links
 * opened apart from the app, and its images resolved: a data image stays, an SVG file of the
 * repo is marked `data-repo-image` for the page to read as text, and any other image becomes a
 * link that says why it is not shown.
 */
export function renderMarkdown(text: string, ctx: LinkContext): DocumentFragment {
  const frag = purify.sanitize(md.render(text), PURIFY) as DocumentFragment
  const doc = frag.ownerDocument
  const own = ctx.href(ctx.path)

  const seen = new Map<string, number>()
  for (const h of frag.querySelectorAll('h1, h2, h3, h4, h5, h6')) {
    const s = slug(h.textContent ?? '')
    if (!s) continue
    const n = seen.get(s) ?? 0
    seen.set(s, n + 1)
    h.id = ANCHOR_PREFIX + (n ? `${s}-${n}` : s)
  }

  for (const a of frag.querySelectorAll('a')) {
    const raw = a.getAttribute('href')
    if (raw === null) continue
    if (raw.startsWith('#')) {
      a.setAttribute('href', own)
      a.dataset.anchor = ANCHOR_PREFIX + slug(fragmentOf(raw))
    } else if (/^[a-z][a-z0-9+.-]*:/i.test(raw) || raw.startsWith('//')) {
      if (SAFE_SCHEME.test(raw)) {
        a.setAttribute('rel', 'noopener noreferrer')
        if (!/^mailto:/i.test(raw)) a.setAttribute('target', '_blank')
      } else {
        a.removeAttribute('href')
      }
    } else {
      const to = resolveRef(ctx.path, raw)
      if (to === null) {
        a.removeAttribute('href')
        a.setAttribute('title', `${raw} is outside the repo`)
      } else {
        a.setAttribute('href', ctx.href(to))
        const f = fragmentOf(raw)
        if (f) a.dataset.anchor = ANCHOR_PREFIX + slug(f)
      }
    }
  }

  for (const img of [...frag.querySelectorAll('img')]) {
    const src = (img.getAttribute('src') ?? '').trim()
    const alt = img.getAttribute('alt') ?? ''
    img.removeAttribute('srcset')
    if (IMAGE_DATA.test(src)) continue
    const to = /^[a-z][a-z0-9+.-]*:/i.test(src) || src.startsWith('//') ? null : resolveRef(ctx.path, src)
    if (to && /\.svg$/i.test(to)) {
      img.removeAttribute('src')
      img.dataset.repoImage = to
      img.setAttribute('alt', alt)
      continue
    }
    const link = doc.createElement('a')
    link.className = 'sh-md-image'
    link.dataset.component = 'MarkdownImage'
    const label = doc.createElement('span')
    label.textContent = `▤ ${alt || 'image'}`
    const why = doc.createElement('span')
    why.className = 'sh-md-image-why'
    if (to) {
      link.setAttribute('href', ctx.href(to))
      why.textContent = ' (not shown: Shepherd reads only text files; select to see the file)'
    } else if (SAFE_SCHEME.test(src) || src.startsWith('//')) {
      link.setAttribute('href', src.startsWith('//') ? `https:${src}` : src)
      link.setAttribute('target', '_blank')
      link.setAttribute('rel', 'noopener noreferrer')
      why.textContent = ' (not loaded: the page fetches nothing from another site)'
    } else {
      why.textContent = ' (not shown: it is outside the repo)'
    }
    link.append(label, why)
    img.replaceWith(link)
  }

  for (const input of [...frag.querySelectorAll('input')]) {
    if (input.getAttribute('type') !== 'checkbox') input.remove()
    else input.setAttribute('disabled', '')
  }
  return frag
}

/** Escapes text for HTML. */
function escape(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

/**
 * Highlighted HTML cut into lines, each closing the spans open at its end and opening them
 * again on the next, so a comment that runs over lines stays styled on each.
 */
export function splitLines(html: string): string[] {
  const out: string[] = []
  const open: string[] = []
  let cur = ''
  for (const piece of html.split(/(<span[^>]*>|<\/span>|\n)/)) {
    if (piece === '\n') {
      out.push(cur + '</span>'.repeat(open.length))
      cur = open.join('')
    } else if (piece.startsWith('<span')) {
      open.push(piece)
      cur += piece
    } else if (piece === '</span>') {
      open.pop()
      cur += piece
    } else cur += piece
  }
  out.push(cur)
  return out
}

/** Past this, a file is shown plain: highlighting it would hold the page up. */
export const HIGHLIGHT_MAX = 64 * 1024

/**
 * A text file as numbered lines, highlighted for `lang` when the highlighter knows it and the
 * file is not too long, else plain. Sanitized like markdown.
 */
export function renderCode(text: string, lang: string): DocumentFragment {
  const body = text.endsWith('\n') ? text.slice(0, -1) : text
  const html = (lang && body.length <= HIGHLIGHT_MAX && highlight(body, lang)) || escape(body)
  const lines = splitLines(html).map((l) => `<span class="sh-hl-line">${l}</span>`)
  return purify.sanitize(lines.join('\n'), { RETURN_DOM_FRAGMENT: true, ALLOWED_TAGS: ['span'], ALLOWED_ATTR: ['class'] }) as DocumentFragment
}
