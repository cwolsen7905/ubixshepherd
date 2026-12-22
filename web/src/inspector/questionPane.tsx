import { useCallback, useEffect, useRef, useState } from 'react'
import { deskQuestions } from '../api/client'
import type { DeskQuestion } from '../api/types'
import { QuestionCard } from '../components/QuestionCard'
import { QuestionList } from '../chat/questions'
import { advanceFrom } from '../chat/strip'
import { waitingKey } from '../model/waitingStep'
import { useShellMode } from '../shell/useMedia'
import { useSnapshot } from '../state/context'
import { DeskThread } from '../state/desk'
import './questionPane.css'

const defaultMake = (w: number) => new DeskThread(w)

/**
 * A desk question in the inspector: the lit question as a decision is shown (its options with
 * the recommendation marked, a box for the person's own words, `1` to `9` and Cmd+Enter), then
 * the open questions as one list with the lit one lit. Sending, Mark answered or Skip drops it
 * and lights the next; the last leaves the empty state. When the last one is cleared the
 * inspector moves on to the next waiting item of any kind, as the other panes do.
 */
export function QuestionPane({ id, make = defaultMake }: { id: number; make?: (workspaceId: number) => DeskThread }) {
  const snap = useSnapshot()
  const mobile = useShellMode() === 'sheet'
  const [got, setQ] = useState<DeskQuestion[] | undefined>(undefined)
  const [failed, setFailed] = useState(false)
  const read = useCallback(() => {
    setFailed(false)
    deskQuestions.list('open').then(setQ, () => setFailed(true))
  }, [])
  useEffect(() => {
    const first = window.setTimeout(read, 0)
    return () => window.clearTimeout(first)
  }, [read])
  const workspaces = snap.status?.workspaces ?? []
  // The questions cleared here, so the last one can hand the inspector on to the next waiting item.
  const cleared = useRef<Set<number>>(new Set())
  // A cleared row leaves the list at once, before the daemon's re-read answers. The light
  // follows it through onSelected, but the just-cleared question is still in the read, so
  // mirror the cleared ids in state (refs cannot be read during render) and keep the full
  // text off a question the rows have already dropped.
  const [hidden, setHidden] = useState<ReadonlySet<number>>(() => new Set())
  // The lit question's own full text, above the rows: the rows stay one line, so a long
  // question would otherwise read only as its truncated title. A click on another row lights
  // it there and moves the full text with it; a new id from outside takes the light back.
  // The list reports every move of the light (including the row it lights after a clear),
  // so this follows it and never resets it on a clear.
  const [picked, setPicked] = useState<number | null>(null)
  const [prevId, setPrevId] = useState(id)
  if (id !== prevId) {
    setPrevId(id)
    setPicked(null)
  }
  const open = got?.filter((x) => x.state === 'open') ?? []
  const shown = open.filter((x) => !hidden.has(x.id))
  const lit = shown.find((x) => x.id === (picked ?? id)) ?? shown[0]
  // A reply posts to the thread of its own question's workspace, one thread per workspace.
  const threads = useRef(new Map<number, DeskThread>())
  const threadFor = useCallback(
    (q: DeskQuestion) => {
      const ws = workspaces.length > 1 ? q.workspace_id : 0
      const have = threads.current.get(ws)
      if (have) return have
      const made = make(ws)
      threads.current.set(ws, made)
      return made
    },
    [make, workspaces.length],
  )
  const onCleared = (clearedId: number) => {
    cleared.current.add(clearedId)
    setHidden((h) => (h.has(clearedId) ? h : new Set(h).add(clearedId)))
    read()
    if (open.every((x) => cleared.current.has(x.id))) {
      const key = waitingKey({ kind: 'question', action: 'reply', question_id: clearedId, title: '' })
      advanceFrom(snap.waiting?.items ?? [], key)
    }
  }
  if (failed && got === undefined) {
    return (
      <p className="inspector-body tone-bad" role="alert">
        Could not read the questions.{' '}
        <button type="button" className="link-button" onClick={read}>
          Try again
        </button>
      </p>
    )
  }
  if (got === undefined) return <p className="inspector-body faint">Reading the questions…</p>
  return (
    <div className="inspector-body question-pane">
      {lit && (
        <div className="question-full" data-component="QuestionFull">
          <QuestionCard q={lit} thread={threadFor} mobile={mobile} hasNext={shown.length > 1 || (snap.waiting?.items.length ?? 0) > 1} onSent={onCleared} />
        </div>
      )}
      <QuestionList questions={got} selected={id} thread={threadFor} withOptions={false} onSelected={setPicked} onCleared={onCleared} />
    </div>
  )
}
