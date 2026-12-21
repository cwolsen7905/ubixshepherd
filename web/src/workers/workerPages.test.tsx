import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { parse } from '../router'
import { pageFor } from '../shell/swap'
import { callsTo, fakeController, worker, workerLane, workerReads, workerRun } from '../test/fakeController'
import { decision, spend, status } from '../test/fixtures'
import { LiveProvider } from '../state/context'
import { Live, type Api, type Clock } from '../state/live'
import { WorkerPane } from './panes'
import { isBehind, spendToday, startOfDay } from './summary'
import { workerWaiting } from './waiting'
import { clusterWork } from './work'
import { WorkerPage } from './WorkerPage'
import { WorkersPage } from './WorkersPage'

afterEach(() => {
  cleanup()
  clusterWork.reset()
  workerWaiting.reset()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

beforeEach(() => {
  window.location.hash = '#/workers'
})

const NOW = Date.parse('2026-11-28T15:00:00')

/** The controller's own live state, at the given version: what the worker page compares against. */
async function withController(version: string, ui: ReactNode) {
  const still: Clock = { now: () => Date.now(), hidden: () => false, setTimeout: () => 0, clearTimeout: () => {} }
  const api = {
    status: async () => status({ version }), lanes: async () => [], runs: async () => [], decisions: async () => [],
    requests: async () => [], spend: async () => spend(), feedLatest: async () => ({ items: [], events: [], last: 0 }), feed: async (after: number) => ({ items: [], events: [], last: after }), next: async () => [],
  } as unknown as Api
  const live = new Live(api, still, async () => ({ count: 0, counts: { decisions: 0, mrs: 0, ship: 0, next: 0 }, items: [] }))
  await act(async () => {
    await live.refresh()
  })
  return render(<LiveProvider live={live}>{ui}</LiveProvider>)
}

describe('worker summary', () => {
  it('is behind only when an older release than the controller, and never for a build without a version', () => {
    expect(isBehind('0.9.0', '0.10.0')).toBe(true)
    expect(isBehind('v1.2.3', '1.2.3')).toBe(false)
    expect(isBehind('1.3.0', '1.2.9')).toBe(false)
    expect(isBehind('1.2.3-rc.1', '1.2.3')).toBe(true)
    expect(isBehind('dev', '1.2.3')).toBe(false)
    expect(isBehind('1.2.3', undefined)).toBe(false)
  })

  it('adds what the runs started today cost, and says when the list read may cut the day short', () => {
    const today = new Date(startOfDay(NOW) + 3600_000).toISOString()
    const yesterday = new Date(startOfDay(NOW) - 3600_000).toISOString()
    const runs = [workerRun({ id: 1, started: today, cost_usd: 1.25 }), workerRun({ id: 2, started: today, cost_usd: 0.5 }), workerRun({ id: 3, started: yesterday, cost_usd: 9 })]
    expect(spendToday(runs, NOW)).toEqual({ usd: 1.75, partial: false })
    const full = Array.from({ length: 100 }, (_, i) => workerRun({ id: i + 1, started: today, cost_usd: 0.01 }))
    expect(spendToday(full, NOW).partial).toBe(true)
  })
})

describe('the Workers page', () => {
  it('lists each worker with its link, version, lanes, running, waiting and spend, and opens one with j and Enter', async () => {
    const started = new Date().toISOString()
    fakeController({
      workers: [
        worker({ name: 'laptop', runs_going: 1, version: '0.9.0' }),
        worker({ name: 'home', online: false, since: '2026-11-28T09:00:00Z', agents: undefined }),
      ],
      reads: { laptop: workerReads({ lanes: [workerLane()], runs: [workerRun({ state: 'running', started, cost_usd: 2 })] }) },
    })
    const user = userEvent.setup()
    render(<WorkersPage />)
    const laptop = (await screen.findByText('laptop')).closest('li') as HTMLElement
    await waitFor(() => expect(laptop).toHaveTextContent('1 open lane'))
    expect(laptop).toHaveTextContent(/online for .* · v0\.9\.0 · 1 open lane · 1 running · 0 waiting · \$2\.00 today/)
    const home = screen.getByText('home').closest('li') as HTMLElement
    expect(home).toHaveTextContent(/offline, last seen .* ago/)
    expect(home.querySelector('[data-component="StatusGlyph"]')).toHaveAttribute('title', 'offline')
    expect(screen.getByText('1 online · 1 offline')).toBeInTheDocument()
    await user.keyboard('j')
    await user.keyboard('j')
    await user.keyboard('{Enter}')
    expect(parse(window.location.hash).open).toEqual({ kind: 'worker', id: 1, worker: 'home' })
    expect(pageFor({ kind: 'worker', id: 1, worker: 'home' })).toBe('#/workers/home')
  })

  it('says a daemon that is not a controller has no workers', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ role: 'alone', daemon_id: 'x' }), { status: 200 })))
    render(<WorkersPage />)
    expect(await screen.findByText('Not a controller')).toBeInTheDocument()
  })

  it('shows a worker’s summary in the side panel, with its recent links', async () => {
    fakeController({
      workers: [worker({ name: 'laptop', history: [{ at: '2026-11-28T10:00:00Z', kind: 'linked', version: '0.9.0' }, { at: '2026-11-28T09:59:00Z', kind: 'dropped', why: 'the worker stopped answering pings' }] })],
      reads: { laptop: workerReads() },
    })
    render(<WorkerPane open={{ kind: 'worker', id: 1, worker: 'laptop' }} />)
    const pane = await screen.findByText(/Its runs, lanes, repos and agents/)
    expect(pane).toHaveAttribute('href', '#/workers/laptop')
    expect(screen.getByText(/dropped: the worker stopped answering pings/)).toBeInTheDocument()
  })
})

describe('a worker’s page', () => {
  const today = () => new Date().toISOString()

  it('shows its link, update, running runs, lanes by group, recent runs, waiting items, repos and agents', async () => {
    fakeController({
      workers: [
        worker({
          name: 'work', version: '0.0.1', repos: [{ origin: 'gitlab.example.com/group/app', name: 'app' }],
          history: [{ at: '2026-11-28T10:00:00Z', kind: 'linked', version: '0.0.1' }],
        }),
      ],
      reads: {
        work: {
          ...workerReads({
            lanes: [workerLane({ id: 4, name: 'fix-login' }), workerLane({ id: 5, name: 'loose' })],
            runs: [workerRun({ id: 9, state: 'running', started: today(), cost_usd: 0.4 }), workerRun({ id: 8, state: 'failed', started: today(), ended: today(), cost_usd: 1.5 })],
            decisions: [{ ...decision({ id: 7, question: 'Which branch on the laptop?' }), agent: 'claude', lane: 'fix-login', repo: 'app' }],
          }),
          'agents/signin': { body: { agents: [{ agent: 'claude', label: 'Claude Code', machine: 'work', kinds: { oauth_token: 'token' }, tenant: { kind: 'oauth_token', set: today() } }] } },
        },
      },
      groups: [{ name: 'shop', repos: [], lanes: 0, spend_today: 0, waiting: 0, worker_lanes: [{ worker: 'work', id: 4, name: 'fix-login', origin: 'gitlab.example.com/group/app', online: true }], worker_repos: [{ worker: 'work', name: 'app', origin: 'gitlab.example.com/group/app' }] }],
    })
    await withController('1.0.0', <WorkerPage name="work" />)
    expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent('work')
    expect(screen.getByText(/update available: the controller runs v1\.0\.0/)).toBeInTheDocument()
    expect(screen.getByText(/linked, v0\.0\.1/)).toBeInTheDocument()
    const running = (await screen.findByText('Run 9 · fix-login')).closest('[data-component="WorkerRunning"]') as HTMLElement
    expect(running).toHaveTextContent(/running for .* · \$0\.40/)
    const lanes = document.querySelector('[data-component="WorkerOpenLanes"]') as HTMLElement
    expect(within(lanes.querySelector('[data-group="shop"]') as HTMLElement).getByText('fix-login')).toBeInTheDocument()
    expect(within(lanes.querySelector('[data-group=""]') as HTMLElement).getByText('loose')).toBeInTheDocument()
    const recent = document.querySelector('[data-component="WorkerRecentRuns"]') as HTMLElement
    expect(within(recent).getByText('Run 8 · fix-login').closest('a')).toHaveAttribute('href', '#/workers/work/runs/8/log')
    expect(recent).toHaveTextContent(/failed · \$1\.50/)
    expect(await screen.findByText('Which branch on the laptop?')).toBeInTheDocument()
    expect(document.querySelector('[data-component="WorkerWaiting"] [data-component="WorkerDecisionAnswer"]')).toBeTruthy()
    expect(screen.getByText(/in shop$/)).toBeInTheDocument()
    const agents = document.querySelector('[data-component="WorkerAgents"]') as HTMLElement
    expect(await within(agents).findByText(/Signed in for the tenant/)).toBeInTheDocument()
    expect(within(agents).getByText(/copilot/).closest('li')).toHaveTextContent('found on its PATH')
  })

  it('says when its version predates the report, and when the link cut its lists', async () => {
    fakeController({ workers: [worker({ capabilities: ['status'], agents: undefined, lanes_truncated: 3, waiting_truncated: 12, repos_truncated: 2, repos: [{ origin: 'gitlab.example.com/g/app', name: 'app' }] })], reads: { work: workerReads() } })
    render(<WorkerPage name="work" />)
    expect(await screen.findByText(/3 more open lanes on work not listed/)).toBeInTheDocument()
    expect(screen.getByText(/12 more items waiting on you on work not in the Inbox/)).toBeInTheDocument()
    expect(screen.getByText(/And 2 more left out of its report/)).toBeInTheDocument()
    expect(screen.getByText(/Not reported: this worker’s version predates the report/)).toBeInTheDocument()
  })

  it('says when its version serves no sign-ins', async () => {
    fakeController({ reads: { work: { ...workerReads(), 'agents/signin': { status: 403, error: 'this worker does not serve GET /v1/agents/signin' } } } })
    render(<WorkerPage name="work" />)
    expect(await screen.findByText(/this worker’s version does not serve them/)).toBeInTheDocument()
  })

  it('revokes only after a confirm, with the destructive button', async () => {
    const f = fakeController()
    const user = userEvent.setup()
    render(<WorkerPage name="work" />)
    await user.click(await screen.findByRole('button', { name: 'Revoke…' }))
    expect(callsTo(f, /\/revoke$/)).toEqual([])
    const dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(callsTo(f, /\/v1\/cluster\/workers\/work\/revoke$/)).toHaveLength(1))
  })

  it('says when no such worker is linked to this controller', async () => {
    fakeController()
    render(<WorkerPage name="nope" />)
    expect(await screen.findByText(/No worker nope on this controller/)).toBeInTheDocument()
  })
})
