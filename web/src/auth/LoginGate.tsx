import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react'
import { ApiError, webSession } from '../api/client'
import { LoginPage } from '../pages/Login'

/** Tells the gate this browser signed out: it shows the sign-in page in place of the app. */
const SignedOut = createContext<(() => void) | null>(null)

/** The gate's "this browser signed out", or null outside a gate. */
export const useSignedOut = () => useContext(SignedOut)

/**
 * Shows the app when the browser has a session and the sign-in page when the daemon says
 * it has none (401). A daemon that cannot be reached shows the app, whose own offline
 * banner says so: a login form would be no use there. A daemon on loopback (plain http)
 * keeps the sign-in link flow: its 401 shows the app's own "run shepherd web" hint.
 *
 * After the person signs out (useSignedOut), the next sign-in reloads the page, so whoever
 * signs in then starts from a fresh app holding nothing of the last user's.
 */
export function LoginGate({
  children,
  read = webSession.read,
  hosted = window.location.protocol === 'https:',
  reload = () => window.location.reload(),
}: {
  children: ReactNode
  read?: () => Promise<unknown>
  /** The daemon is reached over https, which only a hosted daemon is: loopback is plain http and signs in by link. */
  hosted?: boolean
  /** How a sign-in after a sign-out starts the app afresh. */
  reload?: () => void
}) {
  const [state, setState] = useState<'checking' | 'in' | 'out'>('checking')
  const [ended, setEnded] = useState(false)
  const check = useCallback(() => {
    read().then(
      () => setState('in'),
      (e: unknown) => setState(hosted && e instanceof ApiError && e.status === 401 ? 'out' : 'in'),
    )
  }, [read, hosted])
  useEffect(check, [check])
  const signedOut = useCallback(() => {
    setEnded(true)
    setState('out')
  }, [])
  if (state === 'checking') return null
  if (state === 'out') return <LoginPage onSignedIn={ended ? reload : check} />
  return <SignedOut.Provider value={signedOut}>{children}</SignedOut.Provider>
}
