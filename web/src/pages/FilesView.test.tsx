import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { LiveProvider } from '../state/context'
import { Live, type Api, type Clock } from '../state/live'
import { lane, status } from '../test/fixtures'
import { FilesPage } from './Files'

const NOW = Date.parse('2026-10-10T15:00:00Z')
const still: Clock = { now: () => NOW, hidden: () => false, setTimeout: () => 0, clearTimeout: () => {} }

async function show(props: Parameters<typeof FilesPage>[0], lanes = [lane(), lane({ id: 2, repo_id: 2, repo: 'blog', name: 'old', branch: 'old', state: 'closed' })]) {
  const seen: URL[] = []
  vi.stubGlobal('fetch', async (path: string) => {
    seen.push(new URL(path, 'http://x'))
    return new Response(JSON.stringify({ path: '', name: '', kind: 'dir', children: [{ path: 'README.md', name: 'README.md', kind: 'file', size: 10 }] }), { status: 200 })
  })
  const api = {
    status: async () => status(), lanes: async () => lanes, runs: async () => [], decisions: async () => [], requests: async () => [],
    spend: async () => null,
    feedLatest: async () => ({ items: [], events: [], last: 0 }),
    feed: async () => ({ items: [], events: [], last: 0 }),
  } as unknown as Api
  const live = new Live(api, still)
  await act(() => live.refresh())
  render(
    <LiveProvider live={live}>
      <FilesPage {...props} />
    </LiveProvider>,
  )
  return seen
}

afterEach(() => vi.unstubAllGlobals())

describe('the Files page', () => {
  it('reads a lane worktree of the chosen repo', async () => {
    const seen = await show({ repo: 1 })
    expect(await screen.findByText('README.md')).toBeInTheDocument()
    expect(seen.some((u) => u.pathname === '/v1/lanes/1/files')).toBe(true)
    expect(seen.find((u) => u.pathname === '/v1/lanes/1/files')?.searchParams.has('ref')).toBe(false)
    expect(screen.getByRole('combobox', { name: 'Repo' })).toHaveValue('1')
  })

  it('reads a closed lane at its branch, and any ref as given', async () => {
    const seen = await show({ lane: 2 })
    await screen.findByText('README.md')
    expect(seen.find((u) => u.pathname.startsWith('/v1/lanes/'))?.searchParams.get('ref')).toBe('old')
    expect(screen.getByText(/branch was deleted after the merge|If the branch was deleted/)).toBeInTheDocument()
    vi.unstubAllGlobals()
    const again = await show({ lane: 1, gitRef: 'v1.0' })
    await screen.findAllByText('README.md')
    expect(again.filter((u) => u.pathname.startsWith('/v1/lanes/')).at(-1)?.searchParams.get('ref')).toBe('v1.0')
  })

  it('has the shared page header: the way back, Close with Esc, the title and the pickers', async () => {
    await show({ repo: 1 })
    const head = document.querySelector('[data-component="PageHeader"]') as HTMLElement
    expect(within(head).getByRole('link', { name: '← Board' })).toBeInTheDocument()
    expect(within(head).getByRole('button', { name: /^Close\s*Esc$/ })).toBeInTheDocument()
    expect(within(head).getByRole('heading', { level: 1, name: 'Files' })).toBeInTheDocument()
    expect(within(head).getByRole('combobox', { name: 'Repo' })).toBeInTheDocument()
  })

  it('lists every repo to read when no repo has a lane, and says so when there is none', async () => {
    await show({}, [])
    expect(await screen.findByText('No repo to read yet.')).toBeInTheDocument()
    vi.unstubAllGlobals()
    cleanup()
    vi.stubGlobal('fetch', async () => new Response(JSON.stringify({ repos: [{ id: 3, name: 'docs', workspace: 'w', state: 'managed' }] }), { status: 200 }))
    const api = {
      status: async () => status(), lanes: async () => [], runs: async () => [], decisions: async () => [], requests: async () => [],
      spend: async () => null, feedLatest: async () => ({ items: [], events: [], last: 0 }), feed: async () => ({ items: [], events: [], last: 0 }),
    } as unknown as Api
    const live = new Live(api, still)
    await act(() => live.refresh())
    render(<LiveProvider live={live}><FilesPage /></LiveProvider>)
    expect(await screen.findByRole('link', { name: /docs/ })).toHaveAttribute('href', '#/repos/docs/files/')
  })

  it('shows each repo’s group, where it is read, its last commit and open lanes, and filters them', async () => {
    vi.stubGlobal('fetch', async (path: string) => {
      const u = new URL(path, 'http://x')
      const json = (b: unknown) => new Response(JSON.stringify(b), { status: 200 })
      if (u.pathname === '/v1/repos') {
        return json({ repos: [
          { id: 3, name: 'docs', workspace: 'w', state: 'managed', open_lanes: 0, remote: 'git@git.example:acme/docs.git' },
          { id: 4, name: 'api', workspace: 'w', state: 'managed', open_lanes: 2, remote: 'https://git.example/acme/api.git' },
        ] })
      }
      if (u.pathname === '/v1/groups') return json({ groups: [{ name: 'core', repos: ['api'], lanes: 2, running: 0, decisions: 0, requests: 0, waiting: 0, spend_today: 0 }] })
      if (u.pathname === '/v1/repos/4/commits') return json({ ref: 'origin/main', commit: 'a', path: '', commits: [{ commit: 'a'.repeat(40), author: 'Ann', date: '2026-10-10T14:00:00Z', subject: 'Ship the API' }] })
      return json({ ref: 'origin/main', commit: 'b', path: '', commits: [] })
    })
    const api = {
      status: async () => status(), lanes: async () => [], runs: async () => [], decisions: async () => [], requests: async () => [],
      spend: async () => null, feedLatest: async () => ({ items: [], events: [], last: 0 }), feed: async () => ({ items: [], events: [], last: 0 }),
    } as unknown as Api
    const live = new Live(api, still)
    await act(() => live.refresh())
    render(<LiveProvider live={live}><FilesPage /></LiveProvider>)
    const row = (await screen.findByText('Ship the API')).closest('tr') as HTMLElement
    expect(within(row).getByRole('link', { name: /api/ })).toHaveAttribute('href', '#/repos/api/files/')
    expect(within(row).getByText('workspace w · git.example/acme/api')).toBeInTheDocument()
    expect(within(row).getByRole('link', { name: 'core' })).toHaveAttribute('href', '#/groups/core')
    expect(within(row).getByText('main')).toBeInTheDocument()
    expect(row).toHaveTextContent('this daemon')
    expect(row.lastElementChild).toHaveTextContent('2')
    expect(screen.getByText('2 repos')).toBeInTheDocument()
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter repos' }), { target: { value: 'core' } })
    expect(screen.getByText('1 of 2 repos')).toBeInTheDocument()
    expect(screen.queryByText('docs', { selector: '.sh-repo-name' })).toBeNull()
  })
})
