import { useEffect, useState } from 'react'
import { ApiError, daemonInfo } from '../api/client'
import type { WebSession } from '../api/types'
import { Button } from '../ui'
import { signOut as endThis } from './api'
import { useSignedOut } from './LoginGate'

/**
 * "Signed in as alice" and a Sign out button, in the sidebar's footer. It shows only on a
 * hosted daemon, where the session answer names the user who signed in; a loopback session
 * from a sign-in link names none and shows nothing. Sign out ends this browser's session
 * only, so it needs no confirm: other sessions and device tokens keep working. Then the
 * sign-in page shows, ready for the same person or someone else.
 */
export function SignOut({
  read = daemonInfo.session,
  end = endThis,
  onSignedOut,
}: {
  read?: () => Promise<WebSession>
  end?: () => Promise<unknown>
  /** What follows a sign-out; the gate's sign-in page by default. */
  onSignedOut?: () => void
}) {
  const gate = useSignedOut()
  const done = onSignedOut ?? gate ?? (() => window.location.reload())
  const [user, setUser] = useState('')
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState('')

  useEffect(() => {
    let live = true
    read().then(
      (s) => live && setUser(s.user ?? ''),
      () => undefined,
    )
    return () => {
      live = false
    }
  }, [read])

  if (!user) return null
  return (
    <div className="sh-account" data-component="SignOut">
      <div className="sh-account-row">
        <span className="sh-account-who" title={`Signed in as ${user}`}>
          Signed in as <strong>{user}</strong>
        </span>
        <Button
          size="small"
          disabled={busy}
          title="End this browser's session. Other sessions and devices stay signed in."
          onClick={() => {
            setBusy(true)
            setFailure('')
            end().then(done, (e: unknown) => {
              if (e instanceof ApiError && e.status === 401) {
                done()
                return
              }
              setBusy(false)
              setFailure(e instanceof Error ? e.message : String(e))
            })
          }}
        >
          Sign out
        </Button>
      </div>
      {failure && (
        <p className="sh-account-fail" role="alert">
          <span aria-hidden="true">✗ </span>
          Could not sign out: {failure}
        </p>
      )}
    </div>
  )
}
