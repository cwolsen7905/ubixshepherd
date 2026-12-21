import { useEffect, useRef, useState } from 'react'
import type { DeskQuestion } from '../api/types'
import { unmatchedTicks } from '../chat/md'
import { Markdown, inline } from '../conversation/Markdown'
import { since } from '../format'
import { useKeys, useNow } from '../hooks'
import type { DeskThread } from '../state/desk'
import { IdChip } from '../ui'
import { DecisionView } from '../ui/DecisionView'
import { splitQuestion } from './DecisionCard'

/**
 * A desk question shaped like a decision (`DecisionView` part): its id, the question with a
 * headline, the desk's options with its recommendation marked, and a box for the person's own
 * words. `1` to `9` pick an option, Cmd+Enter sends. Sending is a reply to the question in the
 * desk's thread, the same turn as Reply here, so the desk gets the picked option or the words.
 */
export function QuestionCard({
  q, thread, onSent, hasNext = false, mobile = false,
}: {
  q: DeskQuestion
  /** The thread of the question's workspace, or how to find it: the reply posts there. */
  thread: DeskThread | ((q: DeskQuestion) => DeskThread)
  /** Called once the desk has taken the reply, which clears the question. */
  onSent?: (id: number) => void
  /** Another item waits after this one, so the hint says so. */
  hasNext?: boolean
  /** The 390px page: options and buttons at least 44px tall. */
  mobile?: boolean
}) {
  const now = useNow()
  const options = q.options ?? []
  const [choice, setChoice] = useState('')
  const [own, setOwn] = useState('')
  const [sending, setSending] = useState(false)
  const [error, setError] = useState<string | undefined>(undefined)
  const ref = useRef<HTMLDivElement>(null)
  // A new question in the same card starts clean.
  const [prev, setPrev] = useState(q.id)
  if (prev !== q.id) {
    setPrev(q.id)
    setChoice('')
    setOwn('')
    setError(undefined)
  }

  // Number keys pick an option; they never send it.
  useKeys(Object.fromEntries(options.slice(0, 9).map((o, i) => [String(i + 1), () => (setChoice(o), setOwn(''))])), [options.join('\n')])

  const words = own.trim() || choice
  const send = async () => {
    if (!words || sending) return
    setSending(true)
    setError(undefined)
    const ok = await (typeof thread === 'function' ? thread(q) : thread).send(words, null, q.id)
    setSending(false)
    if (ok) onSent?.(q.id)
    else setError('the desk may be busy; try again.')
  }
  // Cmd+Enter or Ctrl+Enter sends; a box elsewhere on the page keeps its own.
  const sendRef = useRef(send)
  useEffect(() => {
    sendRef.current = send
  })
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && !e.defaultPrevented) {
        const t = e.target
        if (t instanceof HTMLElement && t !== document.body && !ref.current?.contains(t) && t.closest('textarea, input, [contenteditable]')) return
        e.preventDefault()
        void sendRef.current()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const { head, body } = splitQuestion(unmatchedTicks(q.text))
  const rec = q.recommendation?.trim()
  const recommended = rec && options.some((o) => o.trim() === rec) ? rec : undefined
  const label = `Question ${q.id}`
  return (
    <div ref={ref} data-component="QuestionCard">
      <DecisionView
        layout={mobile ? 'mobile' : 'page'}
        label={label}
        kind={
          <>
            <IdChip kind="question" id={q.id} />, the front desk asked{q.auto ? ' (recorded by Shepherd from its reply)' : ''}, waiting {since(q.created, now)}
          </>
        }
        question={head ? inline(head) : label}
        context={body ? <Markdown text={body} /> : undefined}
        recommendation={rec && !recommended ? <Markdown text={rec} /> : undefined}
        options={options}
        recommended={recommended}
        picked={own.trim() ? undefined : choice}
        onPick={(o) => {
          setChoice(o)
          setOwn('')
        }}
        own={own}
        onOwn={setOwn}
        onSend={() => void send()}
        canSend={!!words}
        sending={sending}
        hasNext={hasNext}
        error={error}
      />
    </div>
  )
}
