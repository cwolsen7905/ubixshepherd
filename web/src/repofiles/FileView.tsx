// One file of a repo: a toolbar with what it is and what can be done with it, then the
// file, rendered for markdown (with an outline beside a long one) or as numbered lines
// that link to themselves.
import { useCallback, useMemo, useState } from 'react'
import { go, href as routes, type RepoFilesTarget } from '../router'
import { Button } from '../ui'
import { type FileRead } from './api'
import { renderMarkdown } from './render'
import { isMarkdown, languageOf, nameOf, sizeWords } from './paths'
import { base, CopyButton } from './parts'
import { CodeView, lineRange, MarkdownFrag, outlineOf, scrollToHeading, type ReadSvg } from './views'

/** A language's name in words, for the toolbar. */
const LANG_WORDS: Record<string, string> = {
  go: 'Go', typescript: 'TypeScript', javascript: 'JavaScript', json: 'JSON', yaml: 'YAML', bash: 'Shell', python: 'Python',
  css: 'CSS', xml: 'HTML or XML', markdown: 'Markdown', diff: 'Diff', sql: 'SQL', ini: 'INI or TOML', dockerfile: 'Dockerfile', makefile: 'Makefile',
}

/** An outline is worth showing beside a document with at least this many headings. */
const OUTLINE_MIN = 3

/** The app's full address for a hash route, for a link to copy. */
const absolute = (hash: string) => `${window.location.origin}${window.location.pathname}${hash}`

/** Opens a file's text in a new tab, as plain text. */
function openRaw(text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }))
  window.open(url, '_blank', 'noopener,noreferrer')
  window.setTimeout(() => URL.revokeObjectURL(url), 60_000)
}

export function FileBody({ file, fileHref, readSvg }: { file: FileRead; fileHref: (path: string) => string; readSvg?: ReadSvg }) {
  if (file.binary) return <p className="sh-repo-note">This file is binary ({sizeWords(file.size)}), so it is not shown: Shepherd reads only text files.</p>
  if (file.too_large) return <p className="sh-repo-note">This file is {sizeWords(file.size)}, over the 160 KiB Shepherd shows. Read it in a checkout.</p>
  if (file.text === '') return <p className="sh-repo-note">This file is empty.</p>
  if (isMarkdown(file.path)) return <MarkdownDoc file={file} fileHref={fileHref} readSvg={readSvg} outline={false} />
  return <CodeView text={file.text} path={file.path} />
}

/** A markdown file rendered, with its outline beside it when it is long enough to need one. */
function MarkdownDoc({ file, fileHref, readSvg, outline }: { file: FileRead; fileHref: (path: string) => string; readSvg?: ReadSvg; outline: boolean }) {
  const frag = useMemo(() => renderMarkdown(file.text, { path: file.path, href: fileHref }), [file.text, file.path, fileHref])
  const heads = useMemo(() => (outline ? outlineOf(frag) : []), [frag, outline])
  const doc = <MarkdownFrag frag={frag} readSvg={readSvg} />
  if (heads.length < OUTLINE_MIN) return doc
  const top = Math.min(...heads.map((h) => h.level))
  return (
    <div className="sh-repo-doc" data-component="RepoDoc">
      {doc}
      <nav className="sh-repo-outline" aria-label="Outline" data-component="RepoOutline">
        <p className="sh-repo-outline-h">On this page</p>
        <ul>
          {heads.map((h) => (
            <li key={h.id} data-level={h.level - top}>
              <button type="button" onClick={() => scrollToHeading(h.id)} title={h.text}>{h.text}</button>
            </li>
          ))}
        </ul>
      </nav>
    </div>
  )
}

export function FileView({ t, file, fileHref, readSvg }: { t: RepoFilesTarget; file: FileRead; fileHref: (path: string) => string; readSvg: ReadSvg }) {
  const md = isMarkdown(file.path)
  const shown = !file.binary && !file.too_large && file.text !== ''
  const marked = lineRange(t.line)
  // A line asked for shows the source, where lines are.
  const [source, setSource] = useState(Boolean(marked))
  const [wrap, setWrap] = useState(false)
  const lines = shown ? file.text.replace(/\n$/, '').split('\n').length : 0
  const lang = languageOf(file.path)
  const { repo, workspace, worker, ref, lane } = t
  const lineHref = useCallback(
    (n: number) => routes.repoFiles({ repo, workspace, worker, ref, lane, path: file.path, line: String(n) }),
    [repo, workspace, worker, ref, lane, file.path],
  )
  // A plain click marks one line; a shift-click marks the range from the marked line.
  const onCodeClick = (e: React.MouseEvent) => {
    const a = (e.target as HTMLElement).closest?.('a.sh-hl-n')
    if (!(a instanceof HTMLAnchorElement) || e.metaKey || e.ctrlKey || e.button !== 0) return
    e.preventDefault()
    const n = Number(a.dataset.line)
    const line = e.shiftKey && marked ? `${Math.min(marked[0], n)}-${Math.max(marked[0], n)}` : String(n)
    go(routes.repoFiles({ ...base(t), path: file.path, line }))
  }
  const permalink = absolute(routes.repoFiles({ repo: t.repo, path: file.path, workspace: t.workspace, worker: t.worker, ref: file.commit, ...(t.line ? { line: t.line } : {}) }))
  const facts = [
    shown ? `${lines} ${lines === 1 ? 'line' : 'lines'}` : '',
    sizeWords(file.size),
    shown ? LANG_WORDS[lang] ?? (md ? 'Markdown' : 'Plain text') : '',
  ].filter(Boolean)
  return (
    <article className="sh-file-viewer sh-repo-file" aria-label={nameOf(file.path)} data-component="RepoFile">
      <header className="sh-repo-file-bar">
        <span className="sh-repo-file-id">
          <b title={file.path}>{nameOf(file.path)}</b>
          <span className="sh-repo-file-facts">{facts.join(' · ')}</span>
          {file.executable && <span className="sh-tag">executable</span>}
          {file.binary && <span className="sh-tag">binary</span>}
          {file.too_large && <span className="sh-tag">too large</span>}
        </span>
        <span className="sh-repo-file-tools">
          {md && shown && (
            <span className="sh-repo-seg" role="group" aria-label="View">
              <Button size="small" variant={source ? 'ghost' : 'secondary'} aria-pressed={!source} onClick={() => setSource(false)}>Rendered</Button>
              <Button size="small" variant={source ? 'secondary' : 'ghost'} aria-pressed={source} onClick={() => setSource(true)}>Source</Button>
            </span>
          )}
          {shown && (!md || source) && (
            <Button size="small" variant="ghost" aria-pressed={wrap} onClick={() => setWrap((w) => !w)} title="Wrap long lines">{wrap ? 'No wrap' : 'Wrap'}</Button>
          )}
          {shown && <Button size="small" variant="ghost" onClick={() => openRaw(file.text)} title="Open the text alone in a new tab">Raw</Button>}
          <CopyButton text={file.path} what="path">Copy path</CopyButton>
          <CopyButton text={permalink} what="permalink">Copy permalink</CopyButton>
        </span>
      </header>
      {!shown ? (
        <FileBody file={file} fileHref={fileHref} />
      ) : md && !source ? (
        <MarkdownDoc file={file} fileHref={fileHref} readSvg={readSvg} outline />
      ) : (
        <div onClick={onCodeClick}>
          <CodeView text={file.text} path={file.path} lineHref={lineHref} marked={marked} wrap={wrap} />
        </div>
      )}
    </article>
  )
}
