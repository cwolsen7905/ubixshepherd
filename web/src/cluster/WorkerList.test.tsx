import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Worker } from './api'
import { WorkerList } from './WorkerList'

afterEach(cleanup)

const now = () => Date.parse('2026-11-22T12:00:00Z')
const wk = (over: Partial<Worker> = {}): Worker => ({
  name: 'work', enrolled: true, online: true, since: '2026-11-22T10:00:00Z', version: '0.9.0', api_level: 1, runs_going: 1, waiting: 2, daemon_id: 'abc-123', ...over,
})
const ops = (rows: Worker[], over = {}) => ({
  list: async () => rows, add: vi.fn(), revoke: vi.fn(), remove: vi.fn(), confirm: vi.fn(), ...over,
})

describe('WorkerList', () => {
  it('shows each worker with whether it is connected, in words, and its counts', async () => {
    render(<WorkerList ops={ops([wk(), wk({ name: 'home', online: false, since: '2026-11-20T12:00:00Z', runs_going: 0, waiting: 0 })])} now={now} />)
    expect(await screen.findByText('work')).toBeTruthy()
    expect(screen.getByRole('heading', { name: 'Workers' })).toBeTruthy()
    expect(document.querySelector('[data-component="WorkerList"]')).toBeTruthy()
    expect(screen.getByText(/online since 2h ago/)).toBeTruthy()
    expect(screen.getByText(/1 running, 2 waiting/)).toBeTruthy()
    expect(screen.getByText(/offline, last seen 2d ago/)).toBeTruthy()
  })

  it("lists an online worker's tenant, agents and repos, and says when a worker is too old to report them", async () => {
    const rows = [
      wk({ tenant: 'default', capabilities: ['status', 'repos'], agents: ['claude', 'copilot'], repos: [{ origin: 'gitlab.example.com/g/app', name: 'app' }], repos_truncated: 3 }),
      wk({ name: 'old', capabilities: ['status'] }),
      wk({ name: 'bare', capabilities: ['status', 'repos'] }),
      wk({ name: 'away', online: false, capabilities: ['status', 'repos'] }),
    ]
    render(<WorkerList ops={ops(rows)} now={now} />)
    expect(await screen.findByText(/tenant default/)).toBeTruthy()
    expect(screen.getByText('Agents: claude, copilot')).toBeTruthy()
    expect(screen.getByText('gitlab.example.com/g/app')).toBeTruthy()
    expect(screen.getByTitle('gitlab.example.com/g/app').textContent).toContain('app')
    expect(screen.getAllByText(/not reported: this worker's version predates the report/)).toHaveLength(1)
    expect(screen.getByText(/and 3 more left out of the report/)).toBeTruthy()
    expect(screen.getByText('Agents: none found')).toBeTruthy()
    expect(screen.getByText('Repos: none with an origin')).toBeTruthy()
  })

  it('says so when no worker exists and when one waits to enrol or has a changed id', async () => {
    const { unmount } = render(<WorkerList ops={ops([])} now={now} />)
    expect(await screen.findByText(/No worker yet/)).toBeTruthy()
    unmount()
    const confirm = vi.fn(async () => undefined)
    render(<WorkerList ops={ops([wk({ name: 'new', enrolled: false, online: false, since: undefined, code_expires: '2026-11-22T12:05:00Z' }), wk({ name: 'swapped', online: false, pending_id: 'zzz' })], { confirm })} now={now} />)
    expect(await screen.findByText(/waiting to enrol/)).toBeTruthy()
    expect(screen.getByText(/refused: its daemon id changed/)).toBeTruthy()
    await userEvent.setup().click(screen.getByRole('button', { name: 'Confirm new id' }))
    await waitFor(() => expect(confirm).toHaveBeenCalledWith('swapped'))
  })

  it('adds a worker and shows its code once, until hidden', async () => {
    const add = vi.fn(async (name: string) => ({ name, code: 'one-two-three-four-five-six-seven-eight', expires: '2026-11-22T12:05:00Z' }))
    render(<WorkerList ops={ops([], { add })} now={now} />)
    const u = userEvent.setup()
    await u.type(await screen.findByLabelText('Worker name'), 'home')
    await u.click(screen.getByRole('button', { name: 'Add worker' }))
    expect(await screen.findByText('one-two-three-four-five-six-seven-eight')).toBeTruthy()
    expect(add).toHaveBeenCalledWith('home', '')
    await u.click(screen.getByRole('button', { name: 'Hide the code' }))
    expect(screen.queryByText('one-two-three-four-five-six-seven-eight')).toBeNull()
  })

  it("shows each worker's owner, and adds one for a named owner with the whole join command to run", async () => {
    const add = vi.fn(async (name: string) => ({ name, code: 'one-two-three-four-five-six-seven-eight', expires: '2026-11-22T12:05:00Z' }))
    render(<WorkerList ops={ops([wk({ owner: 'alice' }), wk({ name: 'shared', owner: undefined })], { add })} now={now} controller="https://shepherd.example.com" />)
    expect(await screen.findByText(/owner alice/)).toBeTruthy()
    expect(screen.getByText(/no owner/)).toBeTruthy()
    const u = userEvent.setup()
    await u.type(screen.getByLabelText('Worker name'), 'laptop')
    await u.type(screen.getByLabelText('Owner'), 'bob')
    await u.click(screen.getByRole('button', { name: 'Add worker' }))
    await waitFor(() => expect(add).toHaveBeenCalledWith('laptop', 'bob'))
    const box = await screen.findByRole('status')
    expect(box.getAttribute('data-component')).toBe('EnrolmentCode')
    expect(within(box).getByLabelText('Enrolment code').textContent).toBe('one-two-three-four-five-six-seven-eight')
    expect(within(box).getByLabelText('Join command').textContent).toBe('shepherd cluster join https://shepherd.example.com one-two-three-four-five-six-seven-eight')
    expect(within(box).getByText(/in 5 minutes/)).toBeTruthy()
  })

  it("lists a worker's lanes, kept while it is offline, and says when the link cut its lists", async () => {
    render(<WorkerList ops={ops([wk({ online: false, lanes: [{ id: 4, name: 'fix-login', origin: 'gitlab.example.com/g/app' }], lanes_truncated: 3, waiting_truncated: 12 })])} now={now} />)
    expect(await screen.findByText(/Lanes, as last known: fix-login, and 3 more not shown/)).toBeTruthy()
    expect(screen.getByText(/12 more items waiting on you on work not shown/)).toBeTruthy()
  })

  it('reads the zero time as never linked and no live code', async () => {
    render(<WorkerList ops={ops([wk({ name: 'fresh', enrolled: false, online: false, since: '0001-01-01T00:00:00Z', code_expires: '0001-01-01T00:00:00Z' })])} now={now} />)
    expect(await screen.findByText(/not enrolled/)).toBeTruthy()
    expect(screen.queryByText(/waiting to enrol/)).toBeNull()
  })

  it('revokes only after a confirm', async () => {
    const revoke = vi.fn(async () => undefined)
    render(<WorkerList ops={ops([wk()], { revoke })} now={now} />)
    const u = userEvent.setup()
    await u.click(await screen.findByRole('button', { name: 'Revoke' }))
    const dlg = await screen.findByRole('alertdialog')
    expect(revoke).not.toHaveBeenCalled()
    await u.click(within(dlg).getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(revoke).toHaveBeenCalledWith('work'))
  })
})
