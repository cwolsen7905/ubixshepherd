// Paths in a repo as the file pages name them. A path is repo-relative with forward slashes;
// "" is the root, and a trailing "/" marks a directory.

/** The path without its directory mark. */
export const bare = (p: string) => p.replace(/\/+$/, '')

/** The directory a path is in ("" for the root and for a top-level entry). */
export function dirOf(p: string): string {
  const b = bare(p)
  const i = b.lastIndexOf('/')
  return i < 0 ? '' : b.slice(0, i)
}

/** The last segment: a file's or directory's own name. */
export function nameOf(p: string): string {
  const b = bare(p)
  return b.slice(b.lastIndexOf('/') + 1)
}

/** Each directory on the way to `p`, root excluded: `a/b/c.md` gives `a`, `a/b`. */
export function crumbs(p: string): { name: string; path: string }[] {
  const parts = bare(p).split('/').filter(Boolean)
  return parts.map((name, i) => ({ name, path: parts.slice(0, i + 1).join('/') }))
}

const MARKDOWN = /\.(md|markdown|mdown|mkd)$/i

export const isMarkdown = (p: string) => MARKDOWN.test(p)

/** A directory's readme, as forges pick it: README.md first, then any readme with a markdown or no extension. */
export function pickReadme<T extends { name: string; kind: string }>(entries: readonly T[]): T | undefined {
  const files = entries.filter((e) => e.kind === 'file')
  return (
    files.find((e) => e.name === 'README.md') ??
    files.find((e) => /^readme(\.(md|markdown))?$/i.test(e.name)) ??
    files.find((e) => /^readme\.(txt|rst)$/i.test(e.name))
  )
}

/**
 * The repo path a relative reference in the markdown file `from` names, or null for a URL
 * with a scheme, a protocol-relative URL, a backslash, or a path that climbs out of the repo.
 * `/x` is the repo's root, as forges read it. The query and fragment are dropped; a trailing
 * "/" is kept, so a link to a directory stays one.
 */
export function resolveRef(from: string, ref: string): string | null {
  const r = ref.trim().replace(/[?#].*$/, '')
  if (r === '' || /^[a-z][a-z0-9+.-]*:/i.test(r) || r.startsWith('//') || r.includes('\\')) return null
  let raw: string
  try {
    raw = decodeURIComponent(r)
  } catch {
    return null
  }
  if (raw.includes('\0')) return null
  const parts: string[] = raw.startsWith('/') ? [] : dirOf(from).split('/').filter(Boolean)
  for (const seg of raw.split('/')) {
    if (seg === '' || seg === '.') continue
    if (seg === '..') {
      if (parts.length === 0) return null
      parts.pop()
    } else parts.push(seg)
  }
  const out = parts.join('/')
  return out && raw.endsWith('/') ? `${out}/` : out
}

/** The fragment of a reference, decoded, or '' when it has none. */
export function fragmentOf(ref: string): string {
  const i = ref.indexOf('#')
  if (i < 0) return ''
  try {
    return decodeURIComponent(ref.slice(i + 1))
  } catch {
    return ref.slice(i + 1)
  }
}

/**
 * A heading's anchor as forges write it: lower case, punctuation dropped, spaces as hyphens.
 * The page prefixes it, so a repo's heading can never take an id the app uses.
 */
export function slug(text: string): string {
  return text
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, '')
    .replace(/\s/g, '-')
}

export const ANCHOR_PREFIX = 'user-content-'

const LANGS: Record<string, string> = {
  go: 'go',
  ts: 'typescript', tsx: 'typescript', mts: 'typescript', cts: 'typescript',
  js: 'javascript', jsx: 'javascript', mjs: 'javascript', cjs: 'javascript',
  json: 'json',
  yaml: 'yaml', yml: 'yaml',
  sh: 'bash', bash: 'bash', zsh: 'bash',
  py: 'python',
  css: 'css',
  html: 'xml', htm: 'xml', xml: 'xml', svg: 'xml',
  md: 'markdown', markdown: 'markdown',
  diff: 'diff', patch: 'diff',
  sql: 'sql',
  toml: 'ini', ini: 'ini', cfg: 'ini',
}

/** The highlighter's language for a file, by its name; '' for plain text. */
export function languageOf(p: string): string {
  const name = nameOf(p)
  if (/^dockerfile/i.test(name) || /\.dockerfile$/i.test(name)) return 'dockerfile'
  if (/^(gnu)?makefile$/i.test(name) || /\.mk$/i.test(name)) return 'makefile'
  const ext = /\.([^.]+)$/.exec(name)?.[1]?.toLowerCase() ?? ''
  return LANGS[ext] ?? ''
}

/** A size in words: bytes under a KiB, else KiB or MiB with one decimal. */
export function sizeWords(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`
  return `${(n / (1024 * 1024)).toFixed(1)} MiB`
}
