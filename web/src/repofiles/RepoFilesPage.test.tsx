import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { href, parse } from '../router'
import { LiveProvider } from '../state/context'
import { Live, type Api, type Clock } from '../state/live'
import { lane, spend, status } from '../test/fixtures'
import { RepoFilesPage } from './RepoFilesPage'

const still: Clock = { now: () => Date.parse('2026-12-21T10:00:00Z'), hidden: () => false, setTimeout: () => 0, clearTimeout: () => {} }
const src = { ref: 'origin/main', commit: '1a2b3c4d5e6f7a8b9c0d' }
const repos = { repos: [{ id: 4, name: 'app', workspace: 'work', state: 'managed' }, { id: 9, name: 'gone', workspace: 'work', state: 'suggested' }] }

type Answer = { status?: number; body: unknown }

/** A daemon answering the file reads from `files`, keyed by "files path" or "file path". */
function daemon(files: Record<string, Answer>, list: unknown = repos) {
  const seen: string[] = []
  vi.stubGlobal('fetch', async (path: string) => {
    seen.push(path)
    const u = new URL(path, 'http://x')
    const json = (a: Answer) => new Response(JSON.stringify(a.body), { status: a.status ?? 200 })
    if (u.pathname === '/v1/repos') return json({ body: list })
    const m = /^\/v1\/repos\/4\/(files|file)$/.exec(u.pathname)
    const a = m && files[`${m[1]} ${u.searchParams.get('path') ?? ''}`]
    if (a) return json(a)
    return json({ status: 404, body: { error: `no ${u.searchParams.get('path')} at origin/main` } })
  })
  return seen
}

async function show(ui: ReactNode, live?: { current?: Live }) {
  const api: Api = {
    status: async () => status(),
    lanes: async () => [lane({ id: 3, name: 'feat-docs', repo: 'app', repo_id: 4 })],
    runs: async () => [],
    run: async () => { throw new Error('unused') },
    runLog: async () => { throw new Error('unused') },
    runEvents: async () => { throw new Error('unused') },
    decisions: async () => [],
    requests: async () => [],
    spend: async () => spend(),
    feedLatest: async () => ({ items: [], events: [], last: 0 }),
    feed: async (after) => ({ items: [], events: [], last: after }),
    dismissRun: async () => { throw new Error('unused') },
    undismissRun: async () => { throw new Error('unused') },
    answer: async () => { throw new Error('unused') },
  }
  const l = new Live(api, still)
  if (live) live.current = l
  await act(() => l.refresh())
  let out: ReturnType<typeof render> | undefined
  await act(async () => {
    out = render(<LiveProvider live={l}>{ui}</LiveProvider>)
  })
  return out as ReturnType<typeof render>
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const root: Answer = {
  body: {
    ...src,
    path: '',
    entries: [
      { name: 'docs', path: 'docs', kind: 'dir' },
      { name: 'vendor', path: 'vendor', kind: 'submodule' },
      { name: 'README.md', path: 'README.md', kind: 'file', size: 40 },
      { name: 'run.sh', path: 'run.sh', kind: 'file', size: 2048, executable: true },
    ],
  },
}
const readme: Answer = { body: { ...src, path: 'README.md', size: 40, text: '# App\n\nRead [the guide](docs/guide.md).\n' } }

describe('the route', () => {
  it('reads and writes a repo file address, here and on a worker', () => {
    expect(parse('#/repos/app/files/docs/a%20b.md?ref=v1')).toEqual({ page: 'repo-files', repo: 'app', path: 'docs/a b.md', ref: 'v1' })
    expect(parse('#/repos/app/files')).toEqual({ page: 'repo-files', repo: 'app', path: '' })
    expect(parse('#/workers/w1/repos/a%2Fb/files/docs/?lane=x')).toEqual({ page: 'repo-files', repo: 'a/b', path: 'docs/', lane: 'x', worker: 'w1' })
    expect(parse('#/workers/NOT_OK/repos/app/files/').page).toBe('missing')
    expect(href.repoFiles({ repo: 'a/b', path: 'docs/a b.md', ref: 'v1', worker: 'w1' })).toBe('#/workers/w1/repos/a%2Fb/files/docs/a%20b.md?ref=v1')
    const t = { repo: 'app', path: 'x/y.md', lane: 'l1', workspace: 'work' }
    expect(parse(href.repoFiles(t))).toEqual({ page: 'repo-files', ...t })
  })
})

describe('RepoFilesPage', () => {
  it('lists a directory with its readme rendered under it', async () => {
    daemon({ 'files ': root, 'file README.md': readme })
    await show(<RepoFilesPage repo="app" path="" />)
    expect(await screen.findByRole('heading', { name: 'App' })).toBeInTheDocument()
    const docs = screen.getByRole('link', { name: /docs/ })
    expect(docs).toHaveAttribute('href', '#/repos/app/files/docs/')
    expect(screen.getByText('submodule, not entered')).toBeInTheDocument()
    expect(screen.getByText('2.0 KiB · executable')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'the guide' })).toHaveAttribute('href', '#/repos/app/files/docs/guide.md')
    expect(screen.getByText('origin/main')).toBeInTheDocument()
    expect(screen.getByText('1a2b3c4d5e6f')).toBeInTheDocument()
  })

  it('renders a markdown file and shows its source on request', async () => {
    daemon({ 'file docs/guide.md': { body: { ...src, path: 'docs/guide.md', size: 30, text: '# Guide\n\n- [x] done\n' } } })
    await show(<RepoFilesPage repo="app" path="docs/guide.md" />)
    expect(await screen.findByRole('heading', { name: 'Guide' })).toBeInTheDocument()
    expect(screen.getByRole('checkbox')).toBeChecked()
    fireEvent.click(screen.getByRole('tab', { name: 'View source' }))
    expect(screen.queryByRole('heading', { name: 'Guide' })).toBeNull()
    expect(document.querySelector('[data-component="CodeView"]')?.textContent).toBe('# Guide\n\n- [x] done')
  })

  it('keeps the rendered file when the page renders again with the same address', async () => {
    daemon({ 'file a.md': { body: { ...src, path: 'a.md', size: 30, text: '<details><summary>More</summary>\n\nHidden\n\n</details>\n' } } })
    const live: { current?: Live } = {}
    const r = await show(<RepoFilesPage repo="app" path="a.md" />, live)
    const details = (await screen.findByText('More')).closest('details') as HTMLDetailsElement
    details.open = true
    // The app spreads a new route object into the page on every render.
    await act(async () => {
      r.rerender(<LiveProvider live={live.current as Live}><RepoFilesPage {...{ repo: 'app', path: 'a.md' }} /></LiveProvider>)
    })
    expect(screen.getByText('More').closest('details')).toBe(details)
    expect(details.open).toBe(true)
  })

  it('shows another text file as numbered lines', async () => {
    daemon({ 'file main.go': { body: { ...src, path: 'main.go', size: 20, text: 'package main\n\nfunc main() {}\n' } } })
    await show(<RepoFilesPage repo="app" path="main.go" />)
    await screen.findByText('main.go', { selector: 'b' })
    const code = document.querySelector('[data-component="CodeView"]') as HTMLElement
    expect(code.dataset.lang).toBe('go')
    expect(code.querySelectorAll('.sh-hl-line')).toHaveLength(3)
    expect(screen.queryByRole('tab')).toBeNull()
  })

  it('says why a binary or too large file is not shown, with its size', async () => {
    daemon({
      'file logo.png': { body: { ...src, path: 'logo.png', size: 5000, binary: true, text: '' } },
      'file big.log': { body: { ...src, path: 'big.log', size: 3 * 1024 * 1024, too_large: true, text: '' } },
    })
    await show(<RepoFilesPage repo="app" path="logo.png" />)
    expect(await screen.findByText(/This file is binary \(4\.9 KiB\), so it is not shown/)).toBeInTheDocument()
    cleanup()
    await show(<RepoFilesPage repo="app" path="big.log" />)
    expect(await screen.findByText(/This file is 3\.0 MiB, over the 160 KiB Shepherd shows/)).toBeInTheDocument()
  })

  it('lists a path that turns out to be a directory', async () => {
    daemon({
      'file docs': { status: 400, body: { error: 'docs is a directory, not a file Shepherd reads' } },
      'files docs': { body: { ...src, path: 'docs', entries: [{ name: 'guide.md', path: 'docs/guide.md', kind: 'file', size: 9 }] } },
    })
    await show(<RepoFilesPage repo="app" path="docs" />)
    expect(await screen.findByRole('link', { name: /guide\.md/ })).toHaveAttribute('href', '#/repos/app/files/docs/guide.md')
    expect(screen.getByRole('link', { name: /\.\./ })).toHaveAttribute('href', '#/repos/app/files/')
  })

  it('says what is missing when a path is not there', async () => {
    daemon({})
    await show(<RepoFilesPage repo="app" path="nope.md" />)
    expect(await screen.findByRole('alert')).toHaveTextContent(/no nope\.md at origin\/main\. The path, ref or lane is not there/)
  })

  it('says so when no managed repo has the name, and asks which when two do', async () => {
    daemon({})
    await show(<RepoFilesPage repo="gone" path="" />)
    expect(await screen.findByText('No repo named gone.')).toBeInTheDocument()
    cleanup()
    daemon({}, { repos: [{ id: 4, name: 'app', workspace: 'a', state: 'managed' }, { id: 5, name: 'app', workspace: 'b', state: 'managed' }] })
    await show(<RepoFilesPage repo="app" path="" />)
    expect(await screen.findByRole('link', { name: 'b' })).toHaveAttribute('href', '#/repos/app/files/?workspace=b')
  })

  it('reads at a lane picked from the repo’s open lanes', async () => {
    const seen = daemon({ 'files ': root, 'file README.md': readme })
    await show(<RepoFilesPage repo="app" path="" lane="feat-docs" />)
    await screen.findByRole('heading', { name: 'App' })
    expect(seen.some((p) => p.startsWith('/v1/repos/4/files?') && p.includes('lane=feat-docs'))).toBe(true)
    expect(screen.getByRole('combobox', { name: 'Lane' })).toHaveValue('feat-docs')
  })

  it('reads a worker’s repo through the controller', async () => {
    const seen: string[] = []
    vi.stubGlobal('fetch', async (path: string) => {
      seen.push(path)
      const wrap = (body: unknown) => new Response(JSON.stringify({ worker: 'w1', online: true, status: 200, body }), { status: 200 })
      if (path === '/v1/cluster/workers/w1/read/repos') return wrap(repos)
      if (path.startsWith('/v1/cluster/workers/w1/read/repos/4/file?')) return wrap({ ...src, path: 'a.txt', size: 2, text: 'hi' })
      return new Response(JSON.stringify({ workers: [] }), { status: 200 })
    })
    await show(<RepoFilesPage repo="app" path="a.txt" worker="w1" />)
    expect(await screen.findByText('hi')).toBeInTheDocument()
    expect(screen.getByText(/from w1/)).toBeInTheDocument()
  })

  it('reads a repo only workers have from the worker the controller chooses, and offers the others', async () => {
    const seen: string[] = []
    const fetched = new Date(Date.now() - 4 * 60_000).toISOString()
    vi.stubGlobal('fetch', async (path: string) => {
      seen.push(path)
      const wrap = (body: unknown) => new Response(JSON.stringify({ worker: 'mac', online: true, status: 200, body }), { status: 200 })
      if (path === '/v1/repos') return new Response(JSON.stringify({ repos: [] }), { status: 200 })
      if (path.startsWith('/v1/cluster/route?')) {
        return new Response(JSON.stringify({
          worker: 'mac', why: 'the most recently fetched copy', repo: 'app', fetched,
          candidates: [{ worker: 'mac', repo: 'app', fetched }, { worker: 'build', repo: 'app', primary: true }],
        }), { status: 200 })
      }
      if (path === '/v1/cluster/workers/mac/read/repos') return wrap(repos)
      if (path.startsWith('/v1/cluster/workers/mac/read/repos/4/file?')) return wrap({ ...src, path: 'a.txt', size: 2, text: 'hi' })
      return new Response(JSON.stringify({ workers: [] }), { status: 200 })
    })
    await show(<RepoFilesPage repo="app" path="a.txt" />)
    expect(await screen.findByText('hi')).toBeInTheDocument()
    expect(seen).toContain('/v1/cluster/route?for=read&origin=app')
    const from = document.querySelector('[data-component="RepoFilesFrom"]') as HTMLElement
    expect(from).toHaveTextContent('from mac · fetched 4m ago')
    expect(from.title).toBe('Read from mac: the most recently fetched copy')
    const pick = screen.getByRole('combobox', { name: 'Worker' })
    expect([...pick.querySelectorAll('option')].map((o) => o.textContent)).toEqual(['mac (chosen by rule)', 'mac · fetched 4m ago', 'build · primary · never fetched'])
    fireEvent.change(pick, { target: { value: 'build' } })
    expect(window.location.hash).toBe('#/workers/build/repos/app/files/a.txt')
  })
})
