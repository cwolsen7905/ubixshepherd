import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { CSRF_HEADER } from '../api/client'
import { LoginGate } from './LoginGate'
import { SignOut } from './SignOut'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

/** A hosted daemon: the session names its user until the browser signs out, then it is a 401. */
function daemon(user?: string, signoutStatus = 200) {
  let signedIn = true
  const calls: [string, RequestInit | undefined][] = []
  const fetch = vi.fn(async (path: string, init?: RequestInit) => {
    calls.push([path, init])
    if (path === '/v1/web/session') return signedIn ? json({ role: 'web', csrf: 'tok', ...(user ? { user } : {}) }) : json({ error: 'not signed in' }, 401)
    if (path === '/v1/web/signout') {
      signedIn = false
      return signoutStatus === 200 ? json({ ended: 1 }) : json({ error: 'not signed in' }, signoutStatus)
    }
    if (path === '/v1/web/login') {
      signedIn = true
      return json({ csrf: 'tok2' })
    }
    return json({})
  })
  vi.stubGlobal('fetch', fetch)
  return { calls }
}

describe('SignOut', () => {
  it('shows who signed in and Sign out on a hosted daemon', async () => {
    daemon('alice')
    render(<SignOut />)
    const row = await screen.findByText('alice')
    expect(row.closest('[data-component="SignOut"]')?.textContent).toContain('Signed in as alice')
    expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy()
  })

  it('shows nothing when the session names no user, as on loopback', async () => {
    const d = daemon()
    const { container } = render(<SignOut />)
    await vi.waitFor(async () => {
      await act(async () => {})
      expect(d.calls.some(([p]) => p === '/v1/web/session')).toBe(true)
    })
    expect(container.innerHTML).toBe('')
    expect(screen.queryByRole('button', { name: 'Sign out' })).toBeNull()
  })

  it('posts to the sign-out route with the CSRF token, then shows the sign-in page', async () => {
    const d = daemon('alice')
    const reload = vi.fn()
    const u = userEvent.setup()
    render(
      <LoginGate hosted reload={reload}>
        <p>the app</p>
        <SignOut />
      </LoginGate>,
    )
    expect(await screen.findByText('the app')).toBeTruthy()
    await u.click(await screen.findByRole('button', { name: 'Sign out' }))

    expect(await screen.findByRole('heading', { name: 'Sign in to uBixShepherd' })).toBeTruthy()
    expect(screen.queryByText('the app')).toBeNull()
    const out = d.calls.find(([p]) => p === '/v1/web/signout')
    expect(out?.[1]?.method).toBe('POST')
    expect((out?.[1]?.headers as Record<string, string>)[CSRF_HEADER]).toBe('tok')
    expect(d.calls.some(([p]) => p === '/v1/web/signout-all')).toBe(false)

    // Someone else signs in: the page reloads so nothing of alice's is left in memory.
    await u.type(screen.getByLabelText('User'), 'bob')
    await u.type(screen.getByLabelText('Password'), 'bob password')
    await u.type(screen.getByLabelText(/^(Code|Recovery code)$/), '123456')
    await u.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(reload).toHaveBeenCalled())
    const login = d.calls.find(([p]) => p === '/v1/web/login')
    expect(JSON.parse(login?.[1]?.body as string)).toMatchObject({ user: 'bob' })
  })

  it('treats a 401 from sign-out as already signed out', async () => {
    daemon('alice', 401)
    const u = userEvent.setup()
    render(
      <LoginGate hosted>
        <p>the app</p>
        <SignOut />
      </LoginGate>,
    )
    expect(await screen.findByText('the app')).toBeTruthy()
    await u.click(await screen.findByRole('button', { name: 'Sign out' }))

    expect(await screen.findByRole('heading', { name: 'Sign in to uBixShepherd' })).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('says so when the sign-out fails, and stays signed in', async () => {
    daemon('alice')
    const done = vi.fn()
    const u = userEvent.setup()
    render(<SignOut end={() => Promise.reject(new Error('the daemon could not be reached'))} onSignedOut={done} />)
    await u.click(await screen.findByRole('button', { name: 'Sign out' }))
    expect((await screen.findByRole('alert')).textContent).toContain('Could not sign out: the daemon could not be reached')
    expect(done).not.toHaveBeenCalled()
    expect((screen.getByRole('button', { name: 'Sign out' }) as HTMLButtonElement).disabled).toBe(false)
  })
})
