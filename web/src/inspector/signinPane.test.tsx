import { describe, expect, it, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { agentSignIns } from '../api/client'
import type { AgentSignIn, DeskEvent } from '../api/types'
import { deskEntry } from '../chat/rows'
import { Thread } from '../ui/Thread'
import { parseOpen } from '../router'
import { pageFor } from '../shell/swap'
import { ToastProvider } from '../ui'
import { kindOf, SignInPane } from './signinPane'

vi.mock('../api/client', async (orig) => ({
  ...(await orig<typeof import('../api/client')>()),
  agentSignIns: { list: vi.fn(), signIn: vi.fn(), signOut: vi.fn() },
}))

const TOKEN = 'sk-ant-oat01-pastedpastedpastedpasted-1'
const base: AgentSignIn = {
  agent: 'claude', label: 'Claude', machine: 'shepherd-0', for_user: true, can_tenant: false,
  kinds: { api_key: 'API key', oauth_token: 'token from claude setup-token' },
}

describe('kindOf', () => {
  it('tells the kind from the prefix, and nothing else', () => {
    expect(kindOf(TOKEN)).toBe('oauth_token')
    expect(kindOf('  sk-ant-api03-abcdefghijabcdefghij \n')).toBe('api_key')
    expect(kindOf('')).toBeNull()
    expect(kindOf('sk-ant-admin01-abcdefghijabcdefghij')).toBeNull()
    expect(kindOf('sk-ant-api03 with a space inside it')).toBeNull()
    expect(kindOf('ghp_abcdefghijabcdefghijabcdefghij')).toBeNull()
  })
})

describe('SignInPane', () => {
  beforeEach(() => {
    vi.mocked(agentSignIns.list).mockReset()
    vi.mocked(agentSignIns.signIn).mockReset()
    vi.mocked(agentSignIns.signOut).mockReset()
  })

  it('takes a pasted token after a confirm that says what it is and for whom, then closes with a toast', async () => {
    vi.mocked(agentSignIns.list).mockResolvedValue([base])
    vi.mocked(agentSignIns.signIn).mockResolvedValue({ ...base, user: { kind: 'oauth_token', set: new Date().toISOString() } })
    const user = userEvent.setup()
    const closed = vi.fn()
    render(<ToastProvider><SignInPane agent="claude" onSignedIn={closed} /></ToastProvider>)
    expect(await screen.findByText('shepherd-0')).toBeInTheDocument()
    const send = screen.getByRole('button', { name: 'Sign in' })
    expect(send).toBeDisabled()
    const field = screen.getByLabelText('Key or token')
    expect(field).toHaveAttribute('type', 'password')
    await user.type(field, 'not-a-key-at-all-not-a-key')
    expect(screen.getByText(/Not an Anthropic API key/)).toBeInTheDocument()
    expect(send).toBeDisabled()
    await user.clear(field)
    await user.type(field, TOKEN)
    expect(screen.getByText(/uses the Claude subscription/)).toBeInTheDocument()
    expect(screen.queryByRole('radiogroup')).toBeNull()
    await user.click(send)
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent('For your own desk turns and runs only.')
    expect(agentSignIns.signIn).not.toHaveBeenCalled()
    await user.click(screen.getAllByRole('button', { name: 'Sign in' }).at(-1) as HTMLElement)
    expect(agentSignIns.signIn).toHaveBeenCalledWith('claude', TOKEN, 'user')
    expect(await screen.findByText('Claude is signed in for you.')).toBeInTheDocument()
    expect(closed).toHaveBeenCalledTimes(1)
    expect(field).toHaveValue('')
    expect(document.body.textContent).not.toContain(TOKEN)
  })

  it('lets an admin keep the tenant’s, and signs out with a destructive confirm', async () => {
    const now = new Date().toISOString()
    vi.mocked(agentSignIns.list).mockResolvedValue([{ ...base, can_tenant: true, tenant: { kind: 'api_key', set: now } }])
    vi.mocked(agentSignIns.signOut).mockResolvedValue({ ...base, can_tenant: true })
    vi.mocked(agentSignIns.signIn).mockResolvedValue({ ...base, can_tenant: true, tenant: { kind: 'api_key', set: now } })
    const user = userEvent.setup()
    const closed = vi.fn()
    render(<SignInPane agent="claude" onSignedIn={closed} />)
    expect(await screen.findByText('API key')).toBeInTheDocument()
    await user.click(screen.getByLabelText('Everyone in this tenant'))
    await user.type(screen.getByLabelText('Key or token'), 'sk-ant-api03-abcdefghijabcdefghij')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('alertdialog')).toHaveTextContent('For everyone in this tenant')
    await user.click(screen.getAllByRole('button', { name: 'Sign in' }).at(-1) as HTMLElement)
    expect(agentSignIns.signIn).toHaveBeenCalledWith('claude', 'sk-ant-api03-abcdefghijabcdefghij', 'tenant')
    expect(closed).toHaveBeenCalledTimes(1)

    await user.click(await screen.findByRole('button', { name: 'Sign out' }))
    const out = screen.getAllByRole('button', { name: 'Sign out' }).at(-1) as HTMLElement
    expect(out.className).toContain('sh-btn--broken')
    await user.click(out)
    expect(agentSignIns.signOut).toHaveBeenCalledWith('claude', 'tenant')
    // A sign-out keeps the panel open, showing what is left.
    expect(await screen.findByText('Claude is signed out for the tenant.')).toBeInTheDocument()
    expect(closed).toHaveBeenCalledTimes(1)
  })

  it('stays open and says why when the sign-in is refused', async () => {
    vi.mocked(agentSignIns.list).mockResolvedValue([base])
    vi.mocked(agentSignIns.signIn).mockRejectedValue(new Error('the daemon refused it'))
    const user = userEvent.setup()
    const closed = vi.fn()
    render(<SignInPane agent="claude" onSignedIn={closed} />)
    await user.type(await screen.findByLabelText('Key or token'), TOKEN)
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    await user.click(screen.getAllByRole('button', { name: 'Sign in' }).at(-1) as HTMLElement)
    expect(await screen.findByRole('alert')).toHaveTextContent('the daemon refused it')
    expect(closed).not.toHaveBeenCalled()
  })

  it('says when the sign-ins cannot be read', async () => {
    vi.mocked(agentSignIns.list).mockRejectedValue(new Error('the daemon could not be reached'))
    render(<SignInPane agent="claude" />)
    expect(await screen.findByRole('alert')).toHaveTextContent('the daemon could not be reached')
  })
})

describe('reaching the Sign in panel', () => {
  it('is an inspector item whose page is Settings', () => {
    const open = parseOpen('signin:1/claude')
    expect(open).toEqual({ kind: 'signin', id: 1, tab: 'claude' })
    expect(open && pageFor(open)).toBe('#/settings/agents?open=signin%3A1%2Fclaude%2Ffull')
  })

  it('is offered by the desk’s not-signed-in event', () => {
    const e = { seq: 4, kind: 'signin', text: 'Claude isn’t signed in on shepherd-0.', created: '2026-12-03T10:00:00Z' } as DeskEvent
    const entry = deskEntry({ e, key: 'd4', now: Date.now() })
    render(<Thread items={entry ? [entry] : []} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Claude isn’t signed in on shepherd-0.')
    expect(screen.getByRole('link', { name: 'Sign in' }).getAttribute('href')).toContain('open=signin%3A1%2Fclaude')
  })
})
