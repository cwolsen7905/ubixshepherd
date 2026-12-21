import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ConfigChange, ConfigDoc, TenantSettingsDoc } from '../api/types'
import { SettingsPage, THEME_KEY } from './Settings'

const doc = (o: Partial<ConfigDoc> = {}): ConfigDoc => ({
  path: '/h/config.yaml', etag: 'e1', can_write: true,
  raw: { repos: { api: { base_branch: 'dev' } } },
  effective: { daemon: { max_runs: 4, budget: 20, poll: '60s' }, keep_going: { cap: 5 }, desk: {}, chat: {}, opencode: {} },
  defaults: { raw: {}, effective: { gate: 'make check', autonomy: { push: 'human' }, agent: { model: { claude: 'anthropic/claude-sonnet-5' } } }, overridden: [] },
  repos: { api: { raw: { base_branch: 'dev' }, effective: { gate: 'make check', base_branch: 'dev', autonomy: { push: 'human', merge: 'human' } }, overridden: ['base_branch'] } },
  groups: {},
  sections: [
    { id: 'defaults', label: 'Defaults', root: ['defaults'], fields: [] },
    {
      id: 'repo', label: 'Repo profile', root: ['repos'], many: true, inherits: 'defaults',
      fields: [
        { key: ['gate'], kind: 'string', label: 'Gate', group: 'Checks' },
        { key: ['autonomy', 'push'], kind: 'enum', label: 'Push', group: 'Autonomy', choices: ['human', 'shepherd', 'agent'], risk: true },
      ],
    },
  ],
  ...o,
})

interface Seen { method: string; path: string; body?: ConfigChange }

/** A daemon with the given config; `answer` replaces what a preview or save returns. */
function daemon(d: ConfigDoc, answer: (m: string, p: string, b?: ConfigChange) => Response | undefined | Promise<Response | undefined> = () => undefined) {
  const seen: Seen[] = []
  vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
    const method = init?.method ?? 'GET'
    const body = init?.body ? (JSON.parse(String(init.body)) as ConfigChange) : undefined
    seen.push({ method, path, ...(body ? { body } : {}) })
    if (path === '/v1/web/session') return new Response(JSON.stringify({ role: 'web', csrf: 'c' }))
    const custom = await answer(method, path, body)
    if (custom) return custom
    if (path === '/v1/status?detail=1') return new Response(JSON.stringify({ version: '1', detail: { forge: { last_poll: new Date(Date.now() - 41000).toISOString() } } }))
    if (path === '/v1/config' && method === 'GET') return new Response(JSON.stringify(d))
    if (path === '/v1/review-bots') return new Response(JSON.stringify({ as_of: '', bots: [] }))
    if (path === '/v1/agents/signin') {
      return new Response(JSON.stringify({ agents: [{ agent: 'claude', label: 'Claude', machine: 'shepherd-0', for_user: true, can_tenant: false, kinds: { api_key: 'API key', oauth_token: 'token from claude setup-token' } }] }))
    }
    return new Response('{"error":"no"}', { status: 404 })
  })
  return seen
}

const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status })

const withGroups = (): ConfigDoc =>
  doc({
    raw: { repos: { api: {}, web: {}, docs: {} }, groups: { shop: { repos: ['api', 'web'] }, site: { repos: [] } } },
    repos: {
      api: { raw: {}, effective: {}, overridden: [] }, web: { raw: {}, effective: {}, overridden: [] }, docs: { raw: {}, effective: {}, overridden: [] },
    },
    groups: {
      shop: { raw: { repos: ['api', 'web'] }, effective: { repos: ['api', 'web'] } },
      site: { raw: { repos: [] }, effective: { repos: [] } },
    },
    sections: [
      ...doc().sections,
      { id: 'group', label: 'Group', root: ['groups'], many: true, fields: [{ key: ['repos'], kind: 'list', label: 'Repos' }] },
    ],
  })



/** The ops of the latest preview the page asked for, once it has. */
const previewed = async (seen: Seen[]) => {
  await waitFor(() => expect(seen.some((s) => s.path === '/v1/config/preview')).toBe(true))
  return [...seen].reverse().find((s) => s.path === '/v1/config/preview')?.body?.ops
}

const diffOf = (lines: string) => json({ etag: 'e1', diff: lines })

describe('SettingsPage groups', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('adds a group and writes it with an empty repo list', async () => {
    const seen = daemon(withGroups(), (_m, p) => (p === '/v1/config/preview' ? diffOf('+  lab:\n+    repos: []\n') : undefined))
    const user = userEvent.setup()
    render(<SettingsPage section="groups" />)
    await user.type(await screen.findByPlaceholderText('add a group'), 'lab{Enter}')
    expect(await screen.findByText('1 unsaved change')).toBeInTheDocument()
    expect(await previewed(seen)).toEqual([{ path: ['groups', 'lab', 'repos'], value: [] }])
  })

  it('refuses a group name that is not a plain key', async () => {
    daemon(withGroups())
    const user = userEvent.setup()
    render(<SettingsPage section="groups" />)
    await user.type(await screen.findByPlaceholderText('add a group'), 'a b!{Enter}')
    expect(await screen.findByRole('alert')).toHaveTextContent('letters, digits')
  })

  it('shows which group each repo is in, and moves one with a single staged change', async () => {
    const seen = daemon(withGroups(), (_m, p) => (p === '/v1/config/preview' ? diffOf('-    repos: [api, web]\n+    repos: [web]\n') : undefined))
    const user = userEvent.setup()
    render(<SettingsPage section="groups" scope="group:site" />)
    const picker = await screen.findByRole('group', { name: 'Repos' })
    expect(within(picker).getAllByText('in shop: ticking moves it here')).toHaveLength(2)
    expect(within(picker).getByText('in no group')).toBeInTheDocument()
    await user.click(within(picker).getByRole('checkbox', { name: 'api' }))
    expect(within(picker).getByRole('checkbox', { name: 'api' })).toBeChecked()
    expect(await previewed(seen)).toEqual([
      { path: ['groups', 'shop', 'repos'], value: ['web'] },
      { path: ['groups', 'site', 'repos'], value: ['api'] },
    ])
  })

  it('deletes a group only after confirming, and says its repos become unassigned', async () => {
    const seen = daemon(withGroups(), (_m, p) => (p === '/v1/config/preview' ? diffOf('-  shop: ...\n') : undefined))
    const user = userEvent.setup()
    render(<SettingsPage section="groups" scope="group:shop" />)
    await user.click(await screen.findByRole('button', { name: 'Delete group…' }))
    const ask = screen.getByRole('group', { name: 'Delete group shop' })
    expect(ask).toHaveTextContent('api, web) become Ungrouped')
    expect(screen.queryByRole('region', { name: 'Unsaved changes' })).toBeNull()
    await user.click(within(ask).getByRole('button', { name: 'Delete shop' }))
    expect(await previewed(seen)).toEqual([{ path: ['groups', 'shop'], unset: true }])
  })

  it('cannot add or delete in a session that may not save', async () => {
    daemon({ ...withGroups(), can_write: false, why: 'read-only' })
    render(<SettingsPage section="groups" scope="group:shop" />)
    await screen.findByText(/read-only/)
    expect(screen.queryByPlaceholderText('add a group')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Delete group…' })).toBeNull()
  })
})

describe('SettingsPage sections', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    window.localStorage.clear()
    document.documentElement.removeAttribute('data-theme')
  })

  it('puts each part on its own sub-page: General, Agents, and Review bots and merging', async () => {
    daemon(doc())
    const { rerender } = render(<SettingsPage section="general" />)
    await screen.findByText('Daily cap')
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('General')
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)).toEqual(['Budget', 'Limits', 'Forge', 'Appearance', 'Keyboard'])
    expect(screen.getByText('$20.00')).toBeInTheDocument()
    expect(screen.getByText('Parallel lanes')).toBeInTheDocument()
    expect(await screen.findByText(/Polled \d+s ago · every 60s/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Merging for api/ })).toBeNull()
    rerender(<SettingsPage section="agents" />)
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)).toEqual(['Agents', 'Sign-ins', 'Models and permission modes'])
    // The model shows without its provider prefix, the full id in the title.
    expect(screen.getByText('claude-sonnet-5')).toHaveAttribute('title', 'anthropic/claude-sonnet-5')
    expect(screen.queryByText('Daily cap')).toBeNull()
    rerender(<SettingsPage section="merging" />)
    expect(screen.getByRole('button', { name: 'Merging for api: By a person' })).toHaveTextContent('By a person')
    // The review bots are a section of this page now, not a link away; Rules is the Policy page beside it.
    expect(screen.getByRole('region', { name: 'Review bots' })).toBeInTheDocument()
    expect(screen.getAllByRole('link', { name: 'Open' }).map((a) => a.getAttribute('href'))).toEqual(['#/settings/rules'])
  })

  it('keeps a staged change while the person moves between sub-pages, in one diff', async () => {
    const seen = daemon(doc(), (_m, p) => (p === '/v1/config/preview' ? diffOf('+x\n') : undefined))
    const user = userEvent.setup()
    const { rerender } = render(<SettingsPage section="general" />)
    await user.click(await screen.findByRole('button', { name: 'More daily cap' }))
    rerender(<SettingsPage section="merging" />)
    await user.click(screen.getByRole('button', { name: /^Merging for api/ }))
    await user.click(screen.getByRole('menuitemradio', { name: 'After approval' }))
    expect(screen.getByText('2 unsaved changes')).toBeInTheDocument()
    expect(await previewed(seen)).toEqual([
      { path: ['daemon', 'budget'], value: 25 },
      { path: ['repos', 'api', 'autonomy', 'merge'], value: 'after_approval' },
    ])
  })

  it('keeps the staged draft, and its bar, across the Policy pages that are pages of their own', async () => {
    daemon(doc(), (_m, p) => (p === '/v1/config/preview' ? diffOf('+x\n') : undefined))
    const user = userEvent.setup()
    const { rerender } = render(<SettingsPage section="general" />)
    await user.click(await screen.findByRole('button', { name: 'More daily cap' }))
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument()
    for (const [section, title] of [['rules', 'Rules'], ['classifiers', 'Classifiers'], ['guardrails', 'Guardrails']] as const) {
      rerender(<SettingsPage section={section} />)
      expect(await screen.findByRole('heading', { level: 1, name: title })).toBeInTheDocument()
      expect(screen.getByText('1 unsaved change')).toBeInTheDocument()
    }
    rerender(<SettingsPage section="general" />)
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument()
    expect(screen.getByText('$25.00')).toBeInTheDocument()
  })

  it('shows each agent sign-in on the daemon, with Sign in opening its panel', async () => {
    daemon(doc())
    render(<SettingsPage section="agents" />)
    expect(await screen.findByText(/Not signed in by Shepherd on shepherd-0/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Sign Claude in' }).getAttribute('href')).toContain('open=signin%3A1%2Fclaude')
  })

  it('says nothing of an agent\'s usage before it loads or when the read fails, then lanes and spend today', async () => {
    const body = { version: '1', workspaces: [{ id: 1, name: 'acme' }], detail: { forge: { last_poll: new Date().toISOString() } } }
    const claude = (path: string) => path.startsWith('/v1/history/runs') && path.includes('agent=claude')
    // The usage reads wait for the test, so "before it loads" is a state the page is held in, not a race.
    let open!: () => void
    const held = new Promise<void>((r) => (open = r))
    let failing = false
    const seen = daemon(doc(), async (_m, p) => {
      if (p === '/v1/status?detail=1') return json(body)
      if (!p.startsWith('/v1/history/runs')) return undefined
      await held
      if (failing) return json({ error: 'down' }, 500)
      if (claude(p)) return json({ runs: [{ id: 1, lane_id: 7, agent: 'claude', cost_usd: 2 }], count: 1, cost_usd: 2, credits: 0, agents: ['claude'], lanes: [] })
      return json({ runs: [], count: 0, cost_usd: 0, credits: 0, agents: [], lanes: [] })
    })
    const tick = vi.spyOn(window, 'setInterval')
    render(<SettingsPage section="agents" />)
    await screen.findByText('Sign-ins')
    await waitFor(() => expect(seen.some((s) => claude(s.path))).toBe(true))
    // Asked and not yet answered: no figures, no zeros.
    expect(document.querySelector('[data-agent="claude"]')).toBeNull()
    expect(screen.queryByText(/today$/)).toBeNull()
    open()
    expect(await screen.findByText('1 lane · $2.00 today')).toBeInTheDocument()
    // The next refresh fails: the figures go, and none take their place.
    failing = true
    const refreshes = tick.mock.calls.filter(([, ms]) => ms === 30_000).map(([fn]) => fn as () => void)
    tick.mockRestore()
    expect(refreshes.length).toBeGreaterThan(0)
    act(() => refreshes.forEach((fn) => fn()))
    await waitFor(() => expect(document.querySelector('[data-agent="claude"]')).toBeNull())
    expect(screen.queryByText(/today$/)).toBeNull()
  })

  it('writes nothing before Save: staging previews only, Discard drops it', async () => {
    const seen = daemon(doc(), (_m, p) => (p === '/v1/config/preview' ? diffOf('-    budget: 20\n+    budget: 25\n') : undefined))
    const user = userEvent.setup()
    render(<SettingsPage />)
    await user.click(await screen.findByRole('button', { name: 'More daily cap' }))
    expect(screen.getByText('$25.00')).toBeInTheDocument()
    expect(screen.getByText('Not saved · was $20.00')).toBeInTheDocument()
    expect(await previewed(seen)).toEqual([{ path: ['daemon', 'budget'], value: 25 }])
    const diff = await screen.findByRole('region', { name: 'Diff of config.yaml' })
    expect(diff).toHaveTextContent('budget: 25')
    expect(seen.filter((s) => s.method === 'PUT')).toEqual([])
    await user.click(screen.getByRole('button', { name: 'Discard' }))
    expect(screen.queryByText(/Not saved/)).toBeNull()
    expect(screen.getByText('$20.00')).toBeInTheDocument()
    expect(seen.filter((s) => s.method === 'PUT')).toEqual([])
  })

  it('stepping back to the saved value stages nothing', async () => {
    daemon(doc())
    const user = userEvent.setup()
    render(<SettingsPage />)
    await user.click(await screen.findByRole('button', { name: 'More parallel lanes' }))
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Less parallel lanes' }))
    expect(screen.queryByText(/unsaved change/)).toBeNull()
  })

  it('saves what was previewed with the etag it read, after Save', async () => {
    const seen = daemon(doc(), (m, p) => {
      if (p === '/v1/config/preview') return diffOf('-    max_runs: 4\n+    max_runs: 5\n')
      if (p === '/v1/config' && m === 'PUT') return json({ etag: 'e2', diff: '', reloaded: true })
      return undefined
    })
    const user = userEvent.setup()
    render(<SettingsPage />)
    await user.click(await screen.findByRole('button', { name: 'More parallel lanes' }))
    const save = await screen.findByRole('button', { name: 'Save' })
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)
    expect(await screen.findByText(/Saved and reloaded/)).toBeInTheDocument()
    expect(seen.find((s) => s.method === 'PUT')?.body).toMatchObject({ etag: 'e1', ops: [{ path: ['daemon', 'max_runs'], value: 5 }], confirm: [] })
  })

  it('offers after_approval in the merge-rule dropdown, and saves it', async () => {
    const seen = daemon(doc(), (_m, p) => (p === '/v1/config/preview' ? diffOf('+        merge: after_approval\n') : undefined))
    const user = userEvent.setup()
    render(<SettingsPage section="merging" />)
    await user.click(await screen.findByRole('button', { name: /^Merging for api/ }))
    await user.click(screen.getByRole('menuitemradio', { name: 'After approval' }))
    expect(screen.getByText('Not saved · was By a person')).toBeInTheDocument()
    expect(screen.getByText('Shepherd merges once a person approves and the checks hold.')).toBeInTheDocument()
    expect(await previewed(seen)).toEqual([{ path: ['repos', 'api', 'autonomy', 'merge'], value: 'after_approval' }])
  })

  it('marks a risky line with why, and confirms in the modal before it saves', async () => {
    const seen = daemon(doc(), (m, p) => {
      if (p === '/v1/config/preview') {
        return json({ etag: 'e1', diff: '+  repos:\n+    api:\n+      autonomy:\n+        merge: agent\n', risky: [{ path: 'repos.api.autonomy.merge', from: 'human', to: 'agent', why: 'lets an agent merge without the person' }] })
      }
      if (m === 'PUT') return json({ etag: 'e2', diff: '', reloaded: true })
      return undefined
    })
    const user = userEvent.setup()
    render(<SettingsPage section="merging" />)
    await user.click(await screen.findByRole('button', { name: /^Merging for api/ }))
    await user.click(screen.getByRole('menuitemradio', { name: 'By an agent' }))
    expect(screen.getByText('Not saved · was By a person')).toBeInTheDocument()
    const diff = await screen.findByRole('region', { name: 'Diff of config.yaml' })
    await waitFor(() => expect(within(diff).getByText('Risky')).toBeInTheDocument())
    expect(within(diff).getByText('lets an agent merge without the person.')).toBeInTheDocument()
    expect(screen.getByText('1 risky')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save…' }))
    const modal = await screen.findByRole('alertdialog')
    expect(modal).toHaveTextContent('repos.api.autonomy.merge')
    expect(seen.filter((s) => s.method === 'PUT')).toEqual([])
    await user.click(within(modal).getByRole('button', { name: 'Cancel' }))
    expect(seen.filter((s) => s.method === 'PUT')).toEqual([])
    await user.click(screen.getByRole('button', { name: 'Save…' }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Save and reload' }))
    await screen.findByText(/Saved and reloaded/)
    expect(seen.find((s) => s.method === 'PUT')?.body?.confirm).toEqual(['repos.api.autonomy.merge'])
  })

  it('marks the risky key under its own parent, not another section\'s key of the same name', async () => {
    daemon(doc(), (_m, p) =>
      p === '/v1/config/preview'
        ? json({ etag: 'e1', diff: '+  daemon:\n+    merge: x\n+  repos:\n+    api:\n+      autonomy:\n+        merge: agent\n', risky: [{ path: 'repos.api.autonomy.merge', from: 'human', to: 'agent', why: 'lets an agent merge' }] })
        : undefined,
    )
    const user = userEvent.setup()
    render(<SettingsPage section="merging" />)
    await user.click(await screen.findByRole('button', { name: /^Merging for api/ }))
    await user.click(screen.getByRole('menuitemradio', { name: 'By an agent' }))
    const diff = await screen.findByRole('region', { name: 'Diff of config.yaml' })
    await waitFor(() => expect(within(diff).getAllByText(/Risky/)).toHaveLength(1))
    expect(within(diff).getByText('merge: agent').closest('.sh-diff-line')).toHaveTextContent('Risky')
    expect(within(diff).getByText('merge: x').closest('.sh-diff-line')).not.toHaveTextContent('Risky')
  })

  it('lists a risk whose parents the diff does not show, and marks no line for it', async () => {
    daemon(doc(), (_m, p) =>
      p === '/v1/config/preview'
        ? json({ etag: 'e1', diff: '+    merge: agent\n', risky: [{ path: 'repos.api.autonomy.merge', from: 'human', to: 'agent', why: 'lets an agent merge' }] })
        : undefined,
    )
    const user = userEvent.setup()
    render(<SettingsPage section="merging" />)
    await user.click(await screen.findByRole('button', { name: /^Merging for api/ }))
    await user.click(screen.getByRole('menuitemradio', { name: 'By an agent' }))
    const list = await screen.findByRole('list', { name: 'Risky changes not shown on a line' })
    expect(list).toHaveTextContent('repos.api.autonomy.merge')
    expect(within(screen.getByRole('region', { name: 'Diff of config.yaml' })).getByText('merge: agent').closest('.sh-diff-line')).not.toHaveTextContent('Risky')
  })

  it('shows validation problems and offers no save', async () => {
    daemon(doc(), (_m, p) =>
      p === '/v1/config/preview' ? json({ error: 'invalid', problems: ['repos.api.autonomy.merge: "robot" is not human or agent'] }, 422) : undefined,
    )
    const user = userEvent.setup()
    render(<SettingsPage section="merging" />)
    await user.click(await screen.findByRole('button', { name: /^Merging for api/ }))
    await user.click(screen.getByRole('menuitemradio', { name: 'By an agent' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('robot')
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  })

  it('says the file changed on disk, and offers to reload it', async () => {
    daemon(doc(), (m, p) => {
      if (p === '/v1/config/preview') return diffOf('+x\n')
      if (m === 'PUT') return json({ error: 'config.yaml changed on disk' }, 409)
      return undefined
    })
    const user = userEvent.setup()
    render(<SettingsPage />)
    await user.click(await screen.findByRole('button', { name: 'More parallel lanes' }))
    const save = await screen.findByRole('button', { name: 'Save' })
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)
    expect(await screen.findByText(/changed on disk since it was read/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Reload it' })).toBeInTheDocument()
  })

  it('tells a session that may not save, and offers no Save', async () => {
    daemon(doc({ can_write: false, why: 'sign in again with shepherd web --allow-settings' }), (_m, p) => (p === '/v1/config/preview' ? diffOf('+x\n') : undefined))
    const user = userEvent.setup()
    render(<SettingsPage />)
    expect(await screen.findByText(/--allow-settings/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'More parallel lanes' }))
    await screen.findByRole('region', { name: 'Unsaved changes' })
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Save…' })).toBeNull()
  })

  it('applies the theme at once, outside Save, and remembers it in this browser', async () => {
    const seen = daemon(doc())
    const user = userEvent.setup()
    render(<SettingsPage />)
    await user.click(await screen.findByRole('button', { name: 'Dark' }))
    expect(document.documentElement).toHaveAttribute('data-theme', 'dark')
    expect(window.localStorage.getItem(THEME_KEY)).toBe('dark')
    expect(screen.queryByRole('region', { name: 'Unsaved changes' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'System' }))
    expect(document.documentElement).not.toHaveAttribute('data-theme')
    expect(seen.filter((s) => s.method !== 'GET')).toEqual([])
  })

  it('edits a repo profile on Repos: an inherited value greyed until overridden', async () => {
    daemon(doc())
    const user = userEvent.setup()
    render(<SettingsPage section="repos" scope="repo:api" />)
    expect(await screen.findByText('1 set')).toHaveAttribute('title', '1 key set over the defaults')
    const gate = await screen.findByLabelText('Gate')
    expect(gate).toBeDisabled()
    expect(screen.getByText(/inherited: make check/)).toBeInTheDocument()
    expect(screen.getByText(/Raising this gives agents more power/)).toBeInTheDocument()
    await user.click(screen.getByLabelText('Override Gate'))
    await user.clear(screen.getByLabelText('Gate'))
    await user.type(screen.getByLabelText('Gate'), 'go test ./...')
    expect(screen.getByText('1 unsaved change')).toBeInTheDocument()
  })
})

describe('SettingsPage devices', () => {
  const hosted = () =>
    doc({ effective: { daemon: { max_runs: 4, budget: 20, poll: '60s', public: { listen: '0.0.0.0:8443', url: 'https://shepherd.example.com' } }, keep_going: { cap: 5 }, desk: {}, chat: {}, opencode: {} } })

  it('lists device tokens on a hosted daemon', async () => {
    daemon(hosted(), (m, p) =>
      m === 'GET' && p === '/v1/devices'
        ? json({ devices: [{ id: 'd1', name: 'laptop', created: '2026-11-01T00:00:00Z', last_used: '2026-11-04T00:00:00Z', expires: '2026-12-04T00:00:00Z', max_expires: '2027-01-30T00:00:00Z' }] })
        : undefined,
    )
    render(<SettingsPage section="users" />)
    expect(await screen.findByText('laptop')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Sign out everywhere' })).toBeTruthy()
  })

  it('shows no device list on a loopback-only daemon', async () => {
    const seen = daemon(doc())
    render(<SettingsPage section="users" />)
    expect(await screen.findByText(/This daemon is not hosted/)).toBeInTheDocument()
    expect(screen.getByText(/Listing and changing them here is not built yet/)).toBeInTheDocument()
    expect(screen.queryByText('Signed-in devices')).toBeNull()
    expect(seen.some((s) => s.path === '/v1/devices')).toBe(false)
  })
})

describe('SettingsPage workers', () => {
  const effective = (role: string) => ({ daemon: { max_runs: 4, budget: 20, poll: '60s' }, cluster: { role }, keep_going: { cap: 5 }, desk: {}, chat: {}, opencode: {} })
  const list = (m: string, p: string) =>
    m === 'GET' && p === '/v1/cluster'
      ? json({ role: 'controller', daemon_id: 'ctl-1', workers: [{ name: 'work', enrolled: true, online: true, runs_going: 0, waiting: 0 }] })
      : undefined

  it('lists workers on a controller and shows none on a daemon on its own', async () => {
    daemon(doc({ effective: effective('controller') }), list)
    const { unmount } = render(<SettingsPage section="workers" />)
    expect(await screen.findByRole('heading', { level: 2, name: 'Workers' })).toBeTruthy()
    expect(await screen.findByText('work')).toBeTruthy()
    unmount()
    const seen = daemon(doc())
    render(<SettingsPage section="workers" />)
    expect(await screen.findByText(/This daemon is not a controller/)).toBeInTheDocument()
    expect(screen.queryByRole('heading', { level: 2, name: 'Workers' })).toBeNull()
    expect(seen.some((s) => s.path === '/v1/cluster')).toBe(false)
  })

  it('stages a primary worker for reading repos, shows it was none, and previews the change', async () => {
    const seen = daemon(doc({ effective: effective('controller') }), (m, p, body) =>
      p === '/v1/config/preview' ? diffOf(`+  primary_worker: ${String(body?.ops[0]?.value)}\n`) : list(m, p),
    )
    const user = userEvent.setup()
    render(<SettingsPage section="workers" />)
    const field = await screen.findByRole('textbox', { name: 'Primary worker' })
    await user.type(field, 'work')
    expect(screen.getByText('Not saved · was none')).toBeInTheDocument()
    expect(await previewed(seen)).toEqual([{ path: ['cluster', 'primary_worker'], value: 'work' }])
    await user.clear(field)
    expect(screen.queryByText('Not saved · was none')).toBeNull()
  })

  it('still lists workers when the role is the old name, hub', async () => {
    daemon(doc({ effective: effective('hub') }), list)
    render(<SettingsPage section="workers" />)
    expect(await screen.findByRole('heading', { level: 2, name: 'Workers' })).toBeTruthy()
  })
})

describe('SettingsPage tenant settings', () => {
  afterEach(() => vi.unstubAllGlobals())

  const tenant = (): TenantSettingsDoc => {
    const base: Partial<ConfigDoc> = { ...doc({ raw: {} }) }
    delete base.path
    return {
      ...(base as Omit<ConfigDoc, 'path'>), etag: 'v3', tenant: 'acme', version: 3, file: '/h/config.yaml',
      repos: { api: { raw: {}, effective: { gate: 'make check', base_branch: 'dev', autonomy: { push: 'human', merge: 'human' } }, overridden: [] } },
      origins: { 'repos.api.gate': 'file', 'repos.api.base_branch': 'file' },
    }
  }

  it('stays on the config file, with a notice, when the tenant’s settings cannot be read', async () => {
    daemon(doc(), (m, p) => (p === '/v1/tenant-settings' && m === 'GET' ? json({ error: 'no such tenant' }, 403) : undefined))
    const user = userEvent.setup()
    const { rerender } = render(<SettingsPage section="tenant" />)
    const pick = await screen.findByRole('group', { name: 'Settings to edit' })
    await user.click(within(pick).getByRole('button', { name: 'This tenant' }))
    expect(await screen.findByText(/Could not read this tenant’s settings/)).toBeInTheDocument()
    expect(within(screen.getByRole('group', { name: 'Settings to edit' })).getByRole('button', { name: 'Config file' })).toHaveAttribute('aria-pressed', 'true')
    rerender(<SettingsPage section="general" />)
    expect(screen.getByText('Forge watcher')).toBeInTheDocument()
  })

  it('drops a switch still being read when the person picks the config file again', async () => {
    let release: (r: Response) => void = () => {}
    let calls = 0
    daemon(doc(), (m, p) => {
      if (p !== '/v1/tenant-settings' || m !== 'GET') return undefined
      calls++
      // The first read (the file view's) answers at once; the switch's waits.
      return calls === 1 ? json({ error: 'no' }, 404) : new Promise<Response>((r) => { release = r })
    })
    const user = userEvent.setup()
    render(<SettingsPage section="tenant" />)
    const pick = await screen.findByRole('group', { name: 'Settings to edit' })
    await user.click(within(pick).getByRole('button', { name: 'This tenant' }))
    await user.click(within(pick).getByRole('button', { name: 'Config file' }))
    await act(async () => release(json(tenant())))
    expect(within(screen.getByRole('group', { name: 'Settings to edit' })).getByRole('button', { name: 'Config file' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByText(/The settings of tenant acme/)).toBeNull()
  })

  it('marks a config-file key the tenant’s settings override, with the value in force', async () => {
    const over = tenant()
    over.origins = { ...over.origins, 'repos.api.gate': 'tenant', 'repos.api.autonomy.merge': 'tenant' }
    over.repos = { api: { raw: { gate: 'go test ./...' }, effective: { gate: 'go test ./...', autonomy: { push: 'human', merge: 'after_approval' } }, overridden: ['gate'] } }
    daemon(doc(), (m, p) => (p === '/v1/tenant-settings' && m === 'GET' ? json(over) : undefined))
    const { rerender } = render(<SettingsPage section="repos" scope="repo:api" />)
    expect(await screen.findByText(/in force from this tenant’s settings: go test/)).toBeInTheDocument()
    expect(screen.getAllByText('Tenant overrides')).toHaveLength(1)
    rerender(<SettingsPage section="merging" />)
    expect(screen.getByText(/Not in force: this tenant’s settings set it to after_approval/)).toBeInTheDocument()
  })

  it('switches to the tenant’s settings, says an unset value is the file’s, and saves there after confirming a risky line', async () => {
    const seen = daemon(doc(), (m, p) => {
      if (p === '/v1/tenant-settings' && m === 'GET') return json(tenant())
      if (p === '/v1/tenant-settings/preview') {
        return json({ etag: 'v3', diff: '+repos:\n+  api:\n+    autonomy:\n+      merge: agent\n', risky: [{ path: 'repos.api.autonomy.merge', from: 'human', to: 'agent', why: 'lets an agent merge' }] })
      }
      if (p === '/v1/tenant-settings' && m === 'PUT') return json({ etag: 'v4', version: 4, diff: '', applied: true })
      return undefined
    })
    const user = userEvent.setup()
    const { rerender } = render(<SettingsPage section="tenant" />)
    const pick = await screen.findByRole('group', { name: 'Settings to edit' })
    expect(within(pick).getByRole('button', { name: 'Config file' })).toHaveAttribute('aria-pressed', 'true')
    await user.click(within(pick).getByRole('button', { name: 'This tenant' }))
    expect(await screen.findByText(/The settings of tenant acme, kept in the store/)).toBeInTheDocument()
    rerender(<SettingsPage section="repos" scope="repo:api" />)
    expect(screen.getByText(/from the file: make check/)).toBeInTheDocument()
    rerender(<SettingsPage section="general" />)
    expect(screen.queryByText('Forge watcher')).toBeNull()
    rerender(<SettingsPage section="merging" />)
    await user.click(screen.getByRole('button', { name: /^Merging for api/ }))
    await user.click(screen.getByRole('menuitemradio', { name: 'By an agent' }))
    const diff = await screen.findByRole('region', { name: 'Diff of tenant acme settings' })
    await waitFor(() => expect(within(diff).getByText('Risky')).toBeInTheDocument())
    expect(seen.some((s) => s.path === '/v1/config/preview')).toBe(false)
    // Switching away with a staged change is refused, so nothing is lost.
    rerender(<SettingsPage section="tenant" />)
    await user.click(within(screen.getByRole('group', { name: 'Settings to edit' })).getByRole('button', { name: 'Config file' }))
    expect(screen.getByText('Save or discard the staged changes before switching.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save…' }))
    await user.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Save' }))
    await screen.findByText(/Saved and applied/)
    const put = seen.find((s) => s.method === 'PUT')
    expect(put?.path).toBe('/v1/tenant-settings')
    expect(put?.body).toMatchObject({ etag: 'v3', ops: [{ path: ['repos', 'api', 'autonomy', 'merge'], value: 'agent' }], confirm: ['repos.api.autonomy.merge'] })
  })

  it('returns to the config file when tenant settings cannot be read', async () => {
    const seen = daemon(doc(), (m, p) => (p === '/v1/tenant-settings' && m === 'GET' ? json({ error: 'tenant settings forbidden' }, 403) : undefined))
    const user = userEvent.setup()
    const { rerender } = render(<SettingsPage section="tenant" />)
    const pick = await screen.findByRole('group', { name: 'Settings to edit' })
    await user.click(within(pick).getByRole('button', { name: 'This tenant' }))
    expect(await screen.findByText(/Could not read this tenant’s settings/)).toBeInTheDocument()
    expect(within(screen.getByRole('group', { name: 'Settings to edit' })).getByRole('button', { name: 'Config file' })).toHaveAttribute('aria-pressed', 'true')
    rerender(<SettingsPage section="general" />)
    expect(screen.getByText('Daily cap')).toBeInTheDocument()
    expect(seen.some((s) => s.path === '/v1/tenant-settings' && s.method === 'GET')).toBe(true)
  })
})
