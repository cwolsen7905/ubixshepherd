import { useCallback, useState, type KeyboardEvent } from 'react'
import { since } from '../format'
import { useKeys } from '../hooks'
import { Button, Chip, StatusGlyph } from '../ui'
import type { Fresh, WorkerError } from './api'

/** When a stale read was last true, as "5m ago": its `as_of`, else its age back from now. */
export function lastSeen(f: Fresh, now: number): string {
  const at = f.asOf ?? f.offlineSince ?? new Date(now - f.ageSeconds * 1000).toISOString()
  const ago = since(at, now)
  return ago ? `${ago} ago` : 'just now'
}

/**
 * The worker an item is on: its name as a chip, and, while the worker is offline and this is
 * its last answer, when that was.
 */
export function WorkerChip({ worker, fresh, now }: { worker: string; fresh?: Fresh | null; now: number }) {
  return (
    <span className="sh-worker" data-component="WorkerChip" title={`On worker ${worker}`}>
      <Chip>{worker}</Chip>
      {fresh?.stale && (
        <span className="sh-worker-stale">
          <StatusGlyph glyph="○" /> offline, last seen {lastSeen(fresh, now)}
        </span>
      )}
    </span>
  )
}

const LEAD: Record<WorkerError['kind'], string> = {
  offline: 'Not sent',
  unsupported: 'Not supported there',
  conflict: 'Refused',
  timeout: 'No answer in time',
  network: 'Could not reach the controller',
  failed: 'Failed',
}

const sentence = (s: string) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : s)

/**
 * The answer to an action on a worker, in plain words: what was done, or why not. A timeout
 * (and an offline worker or a lost connection) offers "Try again", which sends the same
 * action with the same key, so it is done at most once.
 */
export function WorkerAnswer({ error, done, onRetry, busy }: { error: WorkerError | null; done?: string | null; onRetry?: () => void; busy?: boolean }) {
  if (error) {
    return (
      <div className="sh-worker-answer is-bad" role="alert" data-component="WorkerAnswer" data-kind={error.kind}>
        <span>
          <StatusGlyph glyph="✗" tone="bad" label="Failed" /> {LEAD[error.kind]}: {sentence(error.message.replace(/\.$/, ''))}.
        </span>
        {error.retryable && onRetry && (
          <Button size="small" disabled={busy} onClick={onRetry} title="Sends it again with the same key, so it is done at most once">
            Try again
          </Button>
        )}
      </div>
    )
  }
  if (done) {
    return (
      <div className="sh-worker-answer" role="status" data-component="WorkerAnswer" data-kind="done">
        <span>
          <StatusGlyph glyph="✓" tone="ok" label="Done" /> {done}
        </span>
      </div>
    )
  }
  if (busy) return <div className="sh-worker-answer" role="status" data-component="WorkerAnswer" data-kind="busy">Sending through the controller</div>
  return null
}

/**
 * j, k and Enter over a list of `count` rows. Inside the list they always work; with `global`
 * they also work anywhere on the page, for a page where this list is the only one.
 */
export function useListKeys(count: number, onEnter: (i: number) => void, global: boolean) {
  const [cursor, setCursor] = useState(0)
  // The cursor shows once the person moves it: a list nobody has stepped through marks nothing.
  const [moved, setMoved] = useState(false)
  const at = Math.min(cursor, Math.max(0, count - 1))
  const move = useCallback((d: number) => {
    setMoved(true)
    setCursor((c) => Math.max(0, Math.min(count - 1, Math.min(c, count - 1) + d)))
  }, [count])
  useKeys(
    global && count > 0
      ? { j: () => move(1), k: () => move(-1), Enter: (e) => !(e.target instanceof HTMLElement && e.target.closest('button, a, [role="button"], input, textarea, select')) && onEnter(at) }
      : {},
    [global, count, at, move, onEnter],
  )
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.metaKey || e.ctrlKey || e.altKey) return
    if (e.key === 'j' || e.key === 'k') {
      e.preventDefault()
      // The page's own j and k are for its own list.
      e.stopPropagation()
      move(e.key === 'j' ? 1 : -1)
    }
  }
  return { cursor: moved ? at : -1, setCursor, onKeyDown }
}
