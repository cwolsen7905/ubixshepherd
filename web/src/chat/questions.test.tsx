import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { DeskQuestion } from '../api/types'
import type { DeskThread } from '../state/desk'
import { QuestionActions } from './questions'

const q: DeskQuestion = { id: 5, workspace_id: 1, turn: 2, text: 'Which repo?', state: 'open', created: '2026-10-08T10:00:00Z' }

afterEach(cleanup)

describe('QuestionActions after a reply', () => {
  it('names the question with a chip beside the waiting flag', () => {
    render(<QuestionActions q={q} thread={{ send: async () => true } as unknown as DeskThread} onCleared={() => {}} />)
    expect(screen.getByText('question 5')).toHaveAttribute('data-component', 'IdChip')
  })
  it('keeps Reply here and Skip and does not clear it, so a follow-up can be sent', async () => {
    const send = vi.fn(async () => true)
    const cleared = vi.fn()
    render(<QuestionActions q={q} thread={{ send } as unknown as DeskThread} onCleared={cleared} />)
    await userEvent.click(screen.getByRole('button', { name: 'Reply here' }))
    await userEvent.type(screen.getByRole('textbox'), 'what do you mean?')
    await userEvent.click(screen.getByRole('button', { name: 'Send reply' }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('what do you mean?', null, 5))
    expect(cleared).not.toHaveBeenCalled()
    expect(await screen.findByRole('button', { name: 'Reply here' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Skip' })).toBeInTheDocument()
  })
})

describe('Yes and No buttons', () => {
  const yn: DeskQuestion = { ...q, id: 7, text: 'Is the config valid?' }
  it('send the word as a reply linked to the question and clear it', async () => {
    const send = vi.fn(async () => true)
    const replied = vi.fn()
    render(<QuestionActions q={yn} thread={{ send } as unknown as DeskThread} topicId={3} onCleared={() => {}} onReplied={replied} />)
    await userEvent.click(screen.getByRole('button', { name: 'Yes' }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('Yes', 3, 7))
    expect(replied).toHaveBeenCalled()
  })
  it('send No the same way', async () => {
    const send = vi.fn(async () => true)
    render(<QuestionActions q={yn} thread={{ send } as unknown as DeskThread} onCleared={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'No' }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('No', null, 7))
  })
  it('say so when the send fails, and keep the question', async () => {
    const replied = vi.fn()
    render(<QuestionActions q={yn} thread={{ send: async () => false } as unknown as DeskThread} onCleared={() => {}} onReplied={replied} />)
    await userEvent.click(screen.getByRole('button', { name: 'Yes' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Not sent')
    expect(replied).not.toHaveBeenCalled()
  })
  it('are absent on a question that is no longer open', () => {
    render(<QuestionActions q={{ ...yn, state: 'answered' }} thread={{ send: async () => true } as unknown as DeskThread} onCleared={() => {}} />)
    expect(screen.queryByRole('button', { name: 'Yes' })).toBeNull()
  })
  it('are absent on an open question', () => {
    render(<QuestionActions q={q} thread={{ send: async () => true } as unknown as DeskThread} onCleared={() => {}} />)
    expect(screen.queryByRole('button', { name: 'Yes' })).toBeNull()
  })
})

describe('A question with options under its message', () => {
  const shaped: DeskQuestion = { ...q, id: 9, text: 'Is lane 841 still needed?', options: ['Close it', 'Keep it'], recommendation: 'Close it' }
  it('shows them numbered with the recommendation marked, and sends the picked one as the reply', async () => {
    const send = vi.fn(async () => true)
    const replied = vi.fn()
    render(<QuestionActions q={shaped} thread={{ send } as unknown as DeskThread} onCleared={() => {}} onReplied={replied} />)
    const radios = screen.getAllByRole('radio')
    expect(radios.map((r) => r.textContent)).toEqual(['1Close it (recommended)', '2Keep it'])
    expect(screen.getByText('Recommended: Close it')).toBeInTheDocument()
    // No Yes and No beside options, and nothing to send before a pick.
    expect(screen.queryByRole('button', { name: 'Yes' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Pick an option' })).toBeDisabled()
    await userEvent.click(radios[1] as HTMLElement)
    await userEvent.click(screen.getByRole('button', { name: 'Send “Keep it”' }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('Keep it', null, 9))
    expect(replied).toHaveBeenCalled()
  })
  it('still offers Reply here for the person\'s own words', () => {
    render(<QuestionActions q={shaped} thread={{ send: async () => true } as unknown as DeskThread} onCleared={() => {}} />)
    expect(screen.getByRole('button', { name: 'Reply here' })).toBeInTheDocument()
  })
})
