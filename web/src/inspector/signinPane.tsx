import { useCallback, useEffect, useId, useState } from 'react'
import { agentSignIns, ApiError } from '../api/client'
import type { AgentSignIn, SignInState } from '../api/types'
import { since } from '../format'
import { useNow } from '../hooks'
import { Button, Confirm, OFFLINE_SEND, StatusGlyph, useOffline, useToast } from '../ui'
import { closeInspector } from './fullChrome'

const reason = (e: unknown) => (e instanceof ApiError || e instanceof Error ? e.message : String(e))

/**
 * The kind of a pasted value, told from its prefix as the daemon tells it: a token from
 * `claude setup-token`, an API key, or null for anything else (empty included).
 */
export function kindOf(value: string): 'oauth_token' | 'api_key' | null {
  const v = value.trim()
  if (v.length < 20 || /\s/.test(v)) return null
  if (v.startsWith('sk-ant-oat')) return 'oauth_token'
  if (v.startsWith('sk-ant-api')) return 'api_key'
  return null
}

/** What each kind means for the person: where it comes from and who pays. */
const KIND_WORDS: Record<string, string> = {
  oauth_token: 'Token from claude setup-token: uses the Claude subscription of whoever made it.',
  api_key: 'Anthropic API key: billed to that API account.',
}

type Scope = 'user' | 'tenant'

/** One kept sign-in as a row: what it is and when, with Sign out. */
function KeptRow({ who, state, a, now, busy, onSignOut }: {
  who: string
  state?: SignInState
  a: AgentSignIn
  now: number
  busy: boolean
  onSignOut?: () => void
}) {
  return (
    <li className="sh-signin-row">
      <span className="sh-signin-who">{who}</span>
      {state ? (
        <span className="sh-signin-what">
          <StatusGlyph glyph="✓" tone="ok" label="Signed in" /> {a.kinds[state.kind] ?? state.kind}
          <span className="sh-signin-note"> · set <time dateTime={state.set} title={state.set}>{since(state.set, now) || 'just now'}</time> ago</span>
        </span>
      ) : (
        <span className="sh-signin-what sh-signin-note">
          <StatusGlyph glyph="○" tone="idle" label="Not signed in" /> Not signed in by Shepherd
        </span>
      )}
      {state && onSignOut && (
        <Button variant="ghost" size="small" disabled={busy} onClick={onSignOut}>Sign out</Button>
      )}
    </li>
  )
}

/**
 * The Sign in panel for an agent CLI on the daemon's machine (docs/agent-signin.md): what is
 * kept for the person and their tenant, never a value; a paste field whose kind is told from
 * the prefix; a confirm before it is kept; and Sign out for each kept one.
 */
export function SignInPane({ agent, onSignedIn = closeInspector }: { agent: string; onSignedIn?: () => void }) {
  const now = useNow()
  const toast = useToast()
  const offline = useOffline()
  const field = useId()
  const [a, setA] = useState<AgentSignIn | null>(null)
  const [loadError, setLoadError] = useState('')
  const [value, setValue] = useState('')
  const [scope, setScope] = useState<Scope>('user')
  const [confirming, setConfirming] = useState(false)
  const [leaving, setLeaving] = useState<Scope | null>(null)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  const [notice, setNotice] = useState('')

  const load = useCallback(() => {
    agentSignIns.list().then(
      (list) => {
        const found = list.find((x) => x.agent === agent) ?? null
        setA(found)
        setLoadError(found ? '' : `Shepherd cannot sign in ${agent}.`)
      },
      (e: unknown) => setLoadError(reason(e)),
    )
  }, [agent])
  useEffect(load, [load])

  if (!a) {
    return (
      <div className="inspector-body sh-signin-pane" data-component="SignInPane">
        {loadError ? <p className="tone-bad" role="alert">{loadError}</p> : <p role="status">Reading the sign-in…</p>}
      </div>
    )
  }

  // A caller who is no user (the operator token) keeps the tenant's; one who may not set it keeps their own.
  const where: Scope = !a.for_user ? 'tenant' : a.can_tenant ? scope : 'user'
  const kind = kindOf(value)
  const off = offline.offline ? OFFLINE_SEND : undefined
  // A sign-in that took closes the panel and says so in a toast: what the person came to do
  // is done. A sign-out stays, with the panel showing what is left.
  const act = async (run: () => Promise<AgentSignIn>, done: string, close = false) => {
    setBusy(true)
    setProblem('')
    setNotice('')
    try {
      setA(await run())
      if (close) {
        toast(done, 'ok')
        onSignedIn()
        return
      }
      setNotice(done)
    } catch (e) {
      setProblem(reason(e))
    } finally {
      setBusy(false)
      setConfirming(false)
      setLeaving(null)
    }
  }
  const signIn = () => act(async () => {
    const out = await agentSignIns.signIn(a.agent, value, where)
    setValue('')
    return out
  }, `${a.label} is signed in ${where === 'tenant' ? 'for everyone in this tenant' : 'for you'}.`, true)

  return (
    <div className="inspector-body sh-signin-pane" data-component="SignInPane">
      <p>
        {a.label} runs on <b>{a.machine}</b> for the front desk and agent runs. Paste an Anthropic API key, or a token from{' '}
        <code>claude setup-token</code> made on any machine where you are logged in to Claude.
      </p>
      <h3 className="sh-signin-h">Kept by Shepherd</h3>
      <ul className="sh-signin-kept" aria-label={`${a.label} sign-ins`}>
        {a.for_user && <KeptRow who="For you" state={a.user} a={a} now={now} busy={busy} onSignOut={() => setLeaving('user')} />}
        <KeptRow who="For the tenant" state={a.tenant} a={a} now={now} busy={busy} onSignOut={a.can_tenant ? () => setLeaving('tenant') : undefined} />
      </ul>
      <p className="sh-signin-note">Your desk turns and runs use your own sign-in, else the tenant’s. What Shepherd starts on its own uses the tenant’s.</p>

      <h3 className="sh-signin-h">Sign in</h3>
      <form
        className="sh-signin-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (kind && !off && !busy) setConfirming(true)
        }}
      >
        <label htmlFor={field}>Key or token</label>
        <input
          id={field}
          className="sh-input mono"
          type="password"
          autoComplete="off"
          spellCheck={false}
          value={value}
          disabled={busy}
          placeholder="sk-ant-…"
          onChange={(e) => setValue(e.target.value)}
        />
        <p className="sh-signin-kind" aria-live="polite">
          {value.trim() === '' ? (
            <span className="sh-signin-note">The kind is told from how it starts.</span>
          ) : kind ? (
            <><StatusGlyph glyph="✓" tone="ok" label="Recognised" /> {KIND_WORDS[kind]}</>
          ) : (
            <span className="tone-bad"><StatusGlyph glyph="✗" tone="bad" label="Not recognised" /> Not an Anthropic API key (sk-ant-api…) or a setup-token token (sk-ant-oat…).</span>
          )}
        </p>
        {a.for_user && a.can_tenant && (
          <fieldset className="sh-signin-scope">
            <legend>Who it is for</legend>
            <label><input type="radio" name="signin-scope" checked={scope === 'user'} onChange={() => setScope('user')} /> Just me</label>
            <label><input type="radio" name="signin-scope" checked={scope === 'tenant'} onChange={() => setScope('tenant')} /> Everyone in this tenant</label>
          </fieldset>
        )}
        <div className="sh-signin-actions">
          <Button type="submit" variant="attention" disabled={!kind || busy || !!off} title={off}>
            {busy ? 'Signing in…' : 'Sign in'}
          </Button>
        </div>
      </form>
      {problem && <p className="tone-bad" role="alert">{problem}</p>}
      {notice && <p role="status">{notice}</p>}

      <Confirm
        open={confirming}
        title={`Sign ${a.label} in on ${a.machine}?`}
        items={[
          kind ? KIND_WORDS[kind] : '',
          where === 'tenant' ? 'For everyone in this tenant, and what Shepherd starts on its own.' : 'For your own desk turns and runs only.',
          'Shepherd keeps it on the daemon’s machine and never shows it again. Sign out removes it.',
        ]}
        confirmLabel="Sign in"
        onConfirm={() => void signIn()}
        onCancel={() => setConfirming(false)}
      />
      <Confirm
        open={leaving !== null}
        title={`Sign ${a.label} out ${leaving === 'tenant' ? 'for the tenant' : 'for you'}?`}
        items={[
          'Shepherd forgets the key or token it keeps.',
          leaving === 'tenant' ? 'Work with no sign-in of its own falls back to the CLI’s own login, if any.' : 'Your work falls back to the tenant’s sign-in, if any.',
        ]}
        confirmLabel="Sign out"
        tone="danger"
        onConfirm={() => void act(() => agentSignIns.signOut(a.agent, leaving ?? 'user'), `${a.label} is signed out ${leaving === 'tenant' ? 'for the tenant' : 'for you'}.`)}
        onCancel={() => setLeaving(null)}
      />
    </div>
  )
}
