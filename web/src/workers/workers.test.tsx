import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Waiting } from '../api/types'
import { InboxPage } from '../pages/Inbox'
import { formatOpen, parse, parseOpen } from '../router'
import { LiveProvider } from '../state/context'
import { Live, type Api, type Clock } from '../state/live'
import { callsTo, fakeController, worker, workerLane, workerReads, workerRun } from '../test/fakeController'
import { decision, spend, status } from '../test/fixtures'
import { waitingKey } from '../model/waitingStep'
import { isOpenNow } from '../components/BacklogOpen'
import { popLists } from '../shell/statusItems'
import { normalizeOrigin } from './api'
import { WorkerDecisionAnswer } from './answer'
import { WorkerLaneView } from './LaneView'
import { WorkerLanes, WorkerRuns } from './lists'
import { WorkerOpenLane } from './OpenLane'
import { WorkerPane } from './panes'
import { workerWaiting } from './waiting'
import { clusterWork, readable } from './work'

afterEach(() => {
  cleanup()
  clusterWork.reset()
  workerWaiting.reset()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

beforeEach(() => {
  window.location.hash = '#/board'
})

describe("a worker's work", () => {
  it("lists a worker's lanes, each with its worker's chip", async () => {
    fakeController({ reads: { work: workerReads({ lanes: [workerLane()], runs: [workerRun({ state: 'running', agent: 'claude' })] }) } })
    render(<WorkerLanes />)
    const row = await screen.findByText('fix-login')
    const li = row.closest('li') as HTMLElement
    expect(li).toHaveAttribute('data-worker', 'work')
    expect(within(li).getByText('work')).toHaveAttribute('data-component', 'Chip')
    expect(li.querySelector('[data-component="WorkerChip"]')).toBeTruthy()
    expect(within(li).getByText(/run 9 running/)).toBeInTheDocument()
    expect(document.querySelector('[data-component="WorkerLanes"]')).toBeTruthy()
  })

  it("shows a project's worker lanes under it, and the rest below the groups", async () => {
    fakeController({ reads: { work: workerReads({ lanes: [workerLane({ id: 1, name: 'in-shop' }), workerLane({ id: 2, name: 'in-none' })] }) } })
    const inShop = new Set(['work#1'])
    render(
      <>
        <WorkerLanes only={inShop} project="shop" />
        <WorkerLanes except={inShop} />
        <WorkerLanes only={new Set(['work#9'])} project="web" />
      </>,
    )
    const shop = (await screen.findByText('in-shop')).closest('[data-component="WorkerLanes"]') as HTMLElement
    expect(shop).toHaveAttribute('data-project', 'shop')
    expect(within(shop).queryByText('in-none')).toBeNull()
    const rest = screen.getByText('in-none').closest('[data-component="WorkerLanes"]') as HTMLElement
    expect(rest).not.toHaveAttribute('data-project')
    expect(within(rest).getByText('On workers, in no project')).toBeInTheDocument()
    expect(within(rest).queryByText('in-shop')).toBeNull()
    // A project none of whose lanes is read shows nothing.
    expect(document.querySelector('[data-project="web"]')).toBeNull()
  })

  it('says a stale read is offline, with when it was last seen', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: Date.parse('2026-11-28T12:05:00Z') })
    fakeController({
      workers: [worker({ online: false, since: '2026-11-28T12:00:00Z', agents: undefined })],
      reads: { work: workerReads({ lanes: [workerLane()], stale: { stale: true, as_of: '2026-11-28T12:00:00Z', age_seconds: 300 } }) },
    })
    render(<WorkerLanes />)
    expect(await screen.findByText('fix-login')).toBeInTheDocument()
    expect(screen.getByText(/offline, last seen 5m ago/)).toBeInTheDocument()
  })

  it('opens a lane by asking the route first, then acting on the answered worker with a key', async () => {
    const f = fakeController({
      workers: [worker(), worker({ name: 'home', owner: 'bob' })],
      reads: { work: workerReads(), home: workerReads() },
      route: { worker: 'home', why: 'your own worker' },
      acts: { home: { lanes: [{ body: { id: 31, name: 'fix-login' } }] } },
    })
    window.location.hash = '#/projects?open=repo:2@work'
    render(<WorkerOpenLane worker="work" repoId={2} />)
    const u = userEvent.setup()
    await u.type(await screen.findByLabelText('Lane name'), 'fix-login')
    await u.type(screen.getByLabelText(/^Scope/), 'internal/auth/**, docs/auth.md')
    await u.click(screen.getByRole('button', { name: 'Open lane' }))
    expect(await screen.findByText(/Opened lane fix-login on home \(your own worker\)/)).toBeInTheDocument()
    const route = f.calls.findIndex((c) => c.path.startsWith('/v1/cluster/route'))
    const lane = f.calls.findIndex((c) => c.method === 'POST' && c.path === '/v1/cluster/workers/home/act/lanes')
    expect(route).toBeGreaterThanOrEqual(0)
    expect(lane).toBeGreaterThan(route)
    expect(f.calls[route]?.path).toContain('origin=git@gitlab.example.com:group/app.git')
    expect(f.calls[route]?.path).toContain('agent=claude')
    const sent = f.calls[lane]
    expect(sent?.key).toMatch(/.+\.1$/)
    expect(sent?.body).toEqual({ repo_id: 2, name: 'fix-login', scope: ['internal/auth/**', 'docs/auth.md'], origin: { via: 'web' } })
    // Nothing went to the worker the person happened to click.
    expect(callsTo(f, /workers\/work\/act/)).toHaveLength(0)
    expect(screen.getByRole('link', { name: 'Open lane fix-login' })).toHaveAttribute('href', '#/workers/home/lanes/31')
  })

  it('sends a retry after a timeout with the same key, and a new action with a new one', async () => {
    const f = fakeController({
      acts: {
        work: {
          'decisions/7/answer': [
            { status: 504, error: 'work did not answer within 10s; it may still have done it: send it again with Idempotency-Key: k to get its answer' },
            { body: { id: 7, state: 'answered' } },
          ],
        },
      },
    })
    render(<WorkerDecisionAnswer worker="work" decision={decision({ id: 7, options: ['Yes', 'No'] })} />)
    const u = userEvent.setup()
    await u.click(screen.getByRole('button', { name: /1\. Yes/ }))
    await u.click(screen.getByRole('button', { name: 'Answer' }))
    expect(await screen.findByText(/No answer in time: Work did not answer within 10s/)).toBeInTheDocument()
    await u.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText(/Answered on work/)).toBeInTheDocument()
    const sent = callsTo(f, /act\/decisions\/7\/answer/)
    expect(sent).toHaveLength(2)
    expect(sent[0]?.key).toBeTruthy()
    expect(sent[1]?.key).toBe(sent[0]?.key)
    expect(sent[1]?.body).toEqual({ answer: 'Yes' })
  })

  it.each([
    [503, { error: 'work is offline since 2026-11-28T09:00:00Z: the action was not sent, and is not queued' }, /Not sent: Work is offline since .*the action was not sent, and is not queued\./, true],
    [501, { unsupported: true, note: 'work runs 0.8.0, which does not take actions through the link: upgrade it, or act on it there' }, /Not supported there: Work runs 0\.8\.0, which does not take actions through the link/, false],
    [409, { error: 'that idempotency key was used for another action' }, /Refused: That idempotency key was used for another action\./, false],
    [504, { error: 'work did not answer within 10s; it may still have done it' }, /No answer in time: Work did not answer within 10s; it may still have done it\./, true],
  ])('shows a %i answer plainly', async (code, answer, words, retry) => {
    fakeController({ acts: { work: { 'decisions/7/answer': [{ status: code, ...answer }] } } })
    render(<WorkerDecisionAnswer worker="work" decision={decision({ id: 7 })} />)
    const u = userEvent.setup()
    await u.type(screen.getByLabelText('Your answer'), 'go on')
    await u.click(screen.getByRole('button', { name: 'Answer' }))
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(words)
    expect(alert.querySelector('.sh-glyph--bad')).toBeTruthy()
    expect(within(alert).queryByRole('button', { name: 'Try again' }) !== null).toBe(retry)
  })

  it("refuses a run on a lane whose worker is offline with the route's 409, and sends nothing to it", async () => {
    const f = fakeController({
      reads: { work: workerReads({ lanes: [workerLane()] }) },
      route: { status: 409, error: 'the lane\'s worker work is not online with gitlab.example.com/group/app: a lane stays on the worker that opened it' },
    })
    render(<WorkerLaneView worker="work" id={4} />)
    const u = userEvent.setup()
    await u.type(await screen.findByLabelText('Task'), 'fix the flaky test')
    await u.click(screen.getByRole('button', { name: 'Start run' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/Refused: The lane's worker work is not online/)
    expect(f.calls.find((c) => c.path.startsWith('/v1/cluster/route'))?.path).toContain('worker=work')
    expect(callsTo(f, /act\/runs/)).toHaveLength(0)
  })

  it('routes a lane the controller has stored by its name, and refuses when it answers another worker', async () => {
    const f = fakeController({
      workers: [worker({ lanes: [{ id: 4, name: 'fix-login', origin: 'gitlab.example.com/group/app' }] })],
      reads: { work: { ...workerReads({ lanes: [workerLane()] }), 'runs?lane_id=4&limit=50': { body: [] } } },
      route: { worker: 'home', why: 'the lane\'s own worker' },
    })
    render(<WorkerLaneView worker="work" id={4} />)
    const u = userEvent.setup()
    await u.type(await screen.findByLabelText('Task'), 'fix the flaky test')
    await u.click(screen.getByRole('button', { name: 'Start run' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/Refused: The controller has lane fix-login on home, not work/)
    const route = f.calls.find((c) => c.path.startsWith('/v1/cluster/route'))?.path ?? ''
    expect(route).toContain('lane=fix-login')
    expect(route).not.toContain('worker=')
    expect(callsTo(f, /act\/runs/)).toHaveLength(0)
  })

  it('starts a run on the lane\'s own worker after the route agrees', async () => {
    const f = fakeController({
      reads: { work: { ...workerReads({ lanes: [workerLane()] }), 'runs?lane_id=4&limit=50': { body: [] } } },
      acts: { work: { runs: [{ body: { id: 12, state: 'running' } }] } },
    })
    render(<WorkerLaneView worker="work" id={4} />)
    const u = userEvent.setup()
    await u.selectOptions(await screen.findByLabelText('Agent'), 'copilot')
    await u.type(screen.getByLabelText('Task'), 'fix the flaky test')
    await u.click(screen.getByRole('button', { name: 'Start run' }))
    expect(await screen.findByText(/Started run 12 on work/)).toBeInTheDocument()
    const sent = callsTo(f, /act\/runs$/)
    expect(sent[0]?.body).toEqual({ lane_id: 4, agent: 'copilot', prompt: 'fix the flaky test' })
    expect(sent[0]?.key).toBeTruthy()
  })

  it("ships a lane on its own worker with the person's lantern button, and retries with the same key", async () => {
    const f = fakeController({
      reads: { work: { ...workerReads({ lanes: [workerLane()] }), 'runs?lane_id=4&limit=50': { body: [] } } },
      acts: { work: { 'lanes/4/ship': [{ status: 504, error: 'work did not answer within 10s' }, { body: { lane: 'fix-login', commits: 2, pushed: true, mr: 7, message: 'pushed 2 commits and opened !7' } }] } },
    })
    render(<WorkerLaneView worker="work" id={4} />)
    const u = userEvent.setup()
    const ship = await screen.findByRole('button', { name: 'Ship lane' })
    expect(ship.className).toContain('sh-btn--warn')
    await u.click(ship)
    await u.click(await screen.findByRole('button', { name: 'Try again' }))
    expect(await screen.findByText(/pushed 2 commits and opened !7/)).toBeInTheDocument()
    const sent = callsTo(f, /act\/lanes\/4\/ship$/)
    expect(sent).toHaveLength(2)
    expect(sent[0]?.key).toBeTruthy()
    expect(sent[1]?.key).toBe(sent[0]?.key)
    expect(callsTo(f, /cluster\/route/)).toHaveLength(0)
  })

  it('closes a lane on its own worker only after a destructive confirm, with force when asked', async () => {
    const f = fakeController({
      reads: { work: { ...workerReads({ lanes: [workerLane()] }), 'runs?lane_id=4&limit=50': { body: [] } } },
      acts: { work: { 'lanes/4/close': [{ body: { lane: workerLane(), branch_deleted: false } }] } },
    })
    render(<WorkerLaneView worker="work" id={4} />)
    const u = userEvent.setup()
    await u.click(await screen.findByRole('button', { name: 'Close lane' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByText(/Close lane fix-login on work\?/)).toBeInTheDocument()
    expect(callsTo(f, /act\/lanes\/4\/close/)).toHaveLength(0)
    await u.click(within(dialog).getByRole('checkbox'))
    const confirm = within(dialog).getByRole('button', { name: 'Close lane' })
    expect(confirm.className).toContain('sh-btn--broken')
    await u.click(confirm)
    await waitFor(() => expect(callsTo(f, /act\/lanes\/4\/close$/)).toHaveLength(1))
    const sent = callsTo(f, /act\/lanes\/4\/close$/)
    expect(sent[0]?.body).toEqual({ force: true })
    expect(sent[0]?.key).toBeTruthy()
  })
})

describe('ids per daemon', () => {
  const still: Clock = { now: () => Date.parse('2026-11-28T12:05:00Z'), hidden: () => false, setTimeout: () => 0, clearTimeout: () => {} }

  it('shows the same numeric decision id on the controller and on a worker as two items, each opening its own', async () => {
    fakeController({ reads: { work: workerReads({ decisions: [decision({ id: 7, question: 'Which branch on the laptop?', lane: 'fix-login', repo: 'app' })] }) } })
    // The controller's list carries its worker's item up the link, naming the worker.
    const w: Waiting = {
      count: 2, counts: { decisions: 2, mrs: 0, ship: 0, next: 0 },
      items: [
        { kind: 'decision', id: 'D7', action: 'answer', decision_id: 7, lane: 'a', title: 'Which store on the controller?' },
        { kind: 'decision', id: 'work:D7', action: 'answer', decision_id: 7, lane: 'fix-login', repo: 'app', title: 'Which branch on the laptop?', worker: 'work' },
      ],
    }
    const api = {
      status: async () => status(), lanes: async () => [], runs: async () => [], decisions: async () => [decision({ id: 7, question: 'Which store on the controller?' })],
      requests: async () => [], spend: async () => spend(), feedLatest: async () => ({ items: [], events: [], last: 0 }), feed: async (after: number) => ({ items: [], events: [], last: after }), next: async () => [],
    } as unknown as Api
    const live = new Live(api, still, async () => w)
    await act(async () => {
      await live.refresh()
      await live.readWaiting()
    })
    window.location.hash = '#/inbox'
    render(
      <LiveProvider live={live}>
        <InboxPage />
      </LiveProvider>,
    )
    expect(await screen.findByText('Which branch on the laptop?')).toBeInTheDocument()
    expect(screen.getByText('Which store on the controller?')).toBeInTheDocument()
    const items = document.querySelectorAll('[data-component="InboxItem"]')
    expect(items).toHaveLength(2)
    const keys = Array.from(items).map((el) => el.getAttribute('data-waiting-key'))
    expect(new Set(keys).size).toBe(2)
    const onWorker = Array.from(items).find((el) => el.getAttribute('data-worker') === 'work') as HTMLElement
    expect(within(onWorker).getByText('work')).toHaveAttribute('data-component', 'Chip')
    expect(within(onWorker).getByText('work:D7')).toBeInTheDocument()
    // The controller's own decision 7 carries none of the worker's question.
    const mine = Array.from(items).find((el) => !el.getAttribute('data-worker')) as HTMLElement
    expect(within(mine).queryByText(/laptop/)).toBeNull()
    await userEvent.setup().click(within(onWorker).getByRole('button', { name: /Which branch on the laptop/ }))
    expect(parse(window.location.hash).open).toEqual({ kind: 'decision', id: 7, worker: 'work' })
  })

  it("links a worker's waiting item to the worker's pane, never to the controller's id", () => {
    const lists = popLists({ lanes: [], runs: [], decisions: [], requests: [], next: [], waiting: {
      count: 1, counts: { decisions: 1, mrs: 0, ship: 0, next: 0 },
      items: [{ kind: 'decision', id: 'work:D7', action: 'answer', decision_id: 7, title: 'q', worker: 'work' }],
    } } as unknown as Parameters<typeof popLists>[0], Date.now())
    const hrefs = Object.values(lists).flat().map((it) => it.href)
    expect(hrefs).toContain('#/inbox?open=decision%3A7%40work')
    expect(hrefs).not.toContain('#/decisions?d=7')
  })

  it('shows a worker lane and a controller lane with the same id as different lanes', async () => {
    fakeController({ reads: { work: workerReads({ lanes: [workerLane({ id: 1, name: 'on-laptop' })] }), home: workerReads({ lanes: [workerLane({ id: 1, name: 'on-home' })] }) }, workers: [worker(), worker({ name: 'home' })] })
    render(<WorkerLanes />)
    const a = (await screen.findByText('on-laptop')).closest('li') as HTMLElement
    const b = (await screen.findByText('on-home')).closest('li') as HTMLElement
    expect(a.getAttribute('data-lane-id')).toBe('1')
    expect(b.getAttribute('data-lane-id')).toBe('1')
    expect(a.getAttribute('data-worker')).not.toBe(b.getAttribute('data-worker'))
    await userEvent.setup().click(within(b).getByRole('button'))
    expect(parse(window.location.hash).open).toEqual({ kind: 'lane', id: 1, worker: 'home' })
  })

  it("does not mark the controller's own row open when the worker's item with that id is", () => {
    window.location.hash = '#/board?open=lane:4@work'
    expect(isOpenNow({ kind: 'lane', id: 4 })).toBe(false)
    expect(isOpenNow({ kind: 'lane', id: 4, worker: 'work' })).toBe(true)
    window.location.hash = '#/board?open=lane:4'
    expect(isOpenNow({ kind: 'lane', id: 4, worker: 'work' })).toBe(false)
  })

  it('keys and routes keep the worker beside the id', () => {
    const mine = { kind: 'decision' as const, action: 'answer' as const, decision_id: 7, title: 'x' }
    expect(waitingKey(mine)).not.toBe(waitingKey({ ...mine, worker: 'work' }))
    expect(parseOpen('lane:4@work')).toEqual({ kind: 'lane', id: 4, worker: 'work' })
    expect(parseOpen('run:9@work/full')).toEqual({ kind: 'run', id: 9, worker: 'work', full: true })
    expect(parseOpen('lane:4')).toEqual({ kind: 'lane', id: 4 })
    expect(parseOpen('repo:2')).toBeUndefined()
    expect(parseOpen('lane:4@Bad_Name')).toBeUndefined()
    expect(formatOpen({ kind: 'lane', id: 4, worker: 'work', tab: 'runs' })).toBe('lane:4@work/runs')
    expect(parse('#/workers/work/lanes/4')).toEqual({ page: 'worker-lane', worker: 'work', id: 4 })
    expect(parse('#/workers/work/runs/9/log')).toEqual({ page: 'worker-log', worker: 'work', run: 9 })
    expect(parse('#/workers/work/lanes/4/log').page).toBe('missing')
  })
})

describe('worker panes', () => {
  it("shows a worker's run with its log, read through the controller", async () => {
    const f = fakeController({
      reads: {
        work: {
          ...workerReads(),
          'runs/9': { body: workerRun({ state: 'succeeded', agent: 'claude', prompt: 'fix the flaky test' }) },
          'runs/9/log?offset=0': { body: { data: 'ran the tests\n', offset: 14, done: true } },
        },
      },
    })
    render(<WorkerPane open={{ kind: 'run', id: 9, worker: 'work' }} />)
    expect(await screen.findByText(/fix the flaky test/)).toBeInTheDocument()
    await waitFor(() => expect(callsTo(f, /read\/runs\/9\/log/)).not.toHaveLength(0))
    expect(screen.getByRole('link', { name: 'Read the whole log' })).toHaveAttribute('href', '#/workers/work/runs/9/log')
  })

  it("lists a worker's runs with the chip", async () => {
    fakeController({ reads: { work: workerReads({ runs: [workerRun({ id: 9 }), workerRun({ id: 10, started: '2026-10-08T11:00:00Z' })] }) } })
    render(<WorkerRuns />)
    expect(await screen.findByText(/Run 10 · fix-login/)).toBeInTheDocument()
    expect(document.querySelectorAll('[data-component="WorkerRuns"] [data-worker="work"]')).toHaveLength(2)
  })

  it('reads nothing on a daemon that is not a controller', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ role: 'alone', daemon_id: 'x' }), { status: 200 })))
    render(<WorkerLanes />)
    await waitFor(() => expect(clusterWork.get().ready).toBe(true))
    expect(document.querySelector('[data-component="WorkerLanes"]')).toBeNull()
    expect((fetch as unknown as { mock: { calls: unknown[][] } }).mock.calls.every((c) => c[0] === '/v1/cluster')).toBe(true)
  })
})

describe('readable', () => {
  it('reads workers online or seen once, and not one that never linked', () => {
    expect(readable(worker())).toBe(true)
    expect(readable(worker({ online: false, since: '2026-11-28T09:00:00Z' }))).toBe(true)
    expect(readable(worker({ online: false, since: '0001-01-01T00:00:00Z' }))).toBe(false)
    expect(readable(worker({ online: false, enrolled: false }))).toBe(false)
  })
})

describe('normalizeOrigin', () => {
  it('makes the SSH and HTTPS forms of one repo equal, as the daemon does', () => {
    expect(normalizeOrigin('git@gitlab.example.com:group/app.git')).toBe('gitlab.example.com/group/app')
    expect(normalizeOrigin('https://user@GitLab.example.com:8443/group/app.git/')).toBe('gitlab.example.com/group/app')
    expect(normalizeOrigin('ssh://git@gitlab.example.com:22/group/app')).toBe('gitlab.example.com/group/app')
    expect(normalizeOrigin('')).toBe('')
  })
})
