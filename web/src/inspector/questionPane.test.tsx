import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { WorkspaceSummary } from '../api/types'
import { deskQuestions } from '../api/client'
import type { Api, Clock } from '../state/live'
import { LiveProvider } from '../state/context'
import { Live } from '../state/live'
import { spend, status } from '../test/fixtures'
import { advanceFrom } from '../chat/strip'
import type { DeskThread } from '../state/desk'
import { QuestionPane } from './questionPane'

vi.mock('../chat/strip', async (orig) => ({ ...(await orig<typeof import('../chat/strip')>()), advanceFrom: vi.fn() }))

vi.mock('../api/client', async (orig) => ({
  ...(await orig<typeof import('../api/client')>()),
  deskQuestions: { list: vi.fn(), skip: vi.fn(), answer: vi.fn() },
}))

const still: Clock = { now: () => 0, hidden: () => false, setTimeout: () => 0, clearTimeout: () => {} }
/** The lit question's full text above the rows. */
const full = () => document.querySelector('[data-component="QuestionFull"]') as HTMLElement
/** The rows, without that full text. */
const list = () => document.querySelector('[data-component="QuestionList"]') as HTMLElement
function shown(make?: (w: number) => DeskThread, two = false) {
  const api = {
    status: async () => (two ? status({ workspaces: [...status().workspaces, { ...status().workspaces[0], id: 2, name: 'workspace-2' } as WorkspaceSummary] }) : status()), lanes: async () => [], runs: async () => [], decisions: async () => [], requests: async () => [], spend: async () => spend(),
    feedLatest: async () => ({ items: [], events: [], last: 0 }), feed: async (after: number) => ({ items: [], events: [], last: after }),
  } as unknown as Api
  render(
    <LiveProvider live={new Live(api, still)}>
      <QuestionPane id={4} make={make} />
    </LiveProvider>,
  )
}
const q = { id: 4, workspace_id: 1, turn: 2, text: 'Which branch should I cut from?', state: 'open' as const, created: '2026-10-08T10:00:00Z' }
const other = { id: 5, workspace_id: 1, turn: 3, text: 'Should I tag the release?', state: 'open' as const, created: '2026-10-08T11:00:00Z' }

describe('QuestionPane', () => {
  beforeEach(() => vi.mocked(deskQuestions.list).mockReset())
  it('shows what the desk asked, with Reply and Skip', async () => {
    vi.mocked(deskQuestions.list).mockResolvedValue([q])
    shown()
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionFull"]')).not.toBeNull())
    expect(within(full()).getByText('Which branch should I cut from?')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Skip' })).toBeInTheDocument()
    // The reply row's action carries the question's typed-ID chip.
    expect(within(list()).getByText('question 4')).toHaveAttribute('data-component', 'IdChip')
  })
  it('lists the open questions and lights the one asked for', async () => {
    vi.mocked(deskQuestions.list).mockResolvedValue([other, q])
    shown()
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionList"]')).not.toBeNull())
    expect(within(list()).getByText('Which branch should I cut from?')).toBeInTheDocument()
    expect(within(list()).getByText('Should I tag the release?')).toBeInTheDocument()
    expect(within(list()).getByText('Which branch should I cut from?').closest('.sh-row')).toHaveClass('is-selected')
    expect(within(list()).getByText('Should I tag the release?').closest('.sh-row')).not.toHaveClass('is-selected')
  })
  it('shows the lit question in full above the rows, keeping its line breaks', async () => {
    const long = 'Can I rebuild the image?\n\nIt needs the second line too.\n\n```sh\nrun-a-very-long-command --with --many --flags --so --it --must --wrap --or --scroll --instead --of --being --cut\n```'
    vi.mocked(deskQuestions.list).mockResolvedValue([{ ...q, text: long }])
    shown()
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionFull"]')).not.toBeNull())
    expect(within(full()).getByText('Can I rebuild the image?')).toBeInTheDocument()
    expect(within(full()).getByText('It needs the second line too.')).toBeInTheDocument()
    expect(full().textContent).toContain('run-a-very-long-command --with --many --flags')
  })
  it('moves the full text with the light when the lit row is cleared', async () => {
    const user = userEvent.setup()
    vi.mocked(deskQuestions.skip).mockResolvedValue(undefined as never)
    vi.mocked(deskQuestions.list).mockResolvedValue([q, other])
    shown()
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionList"]')).not.toBeNull())
    await user.click(within(list()).getByText('Should I tag the release?'))
    await vi.waitFor(() => expect(full().textContent).toContain('Should I tag the release?'))
    const row = within(list()).getByText('Should I tag the release?').closest('li') as HTMLElement
    await user.click(within(row).getByRole('button', { name: 'Skip' }))
    await vi.waitFor(() => expect(full().textContent).toContain('Which branch should I cut from?'))
    expect(full().textContent).not.toContain('Should I tag the release?')
  })
  it('shows the empty state when no question is open', async () => {
    vi.mocked(deskQuestions.list).mockResolvedValue([])
    shown()
    expect(await screen.findByText('No open questions.')).toBeInTheDocument()
  })
  it('says when the read failed and reads again on request', async () => {
    const user = userEvent.setup()
    vi.mocked(deskQuestions.list).mockRejectedValueOnce(new Error('down')).mockResolvedValue([q])
    shown()
    expect(await screen.findByText(/Could not read the questions/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Try again' }))
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionList"]')).not.toBeNull())
    expect(within(list()).getByText('Which branch should I cut from?')).toBeInTheDocument()
  })
  it('replies to a question on the thread of its own workspace', async () => {
    const user = userEvent.setup()
    const sends: Record<number, ReturnType<typeof vi.fn>> = { 1: vi.fn(async () => true), 2: vi.fn(async () => true) }
    const make = vi.fn((w: number) => ({ send: sends[w] }) as unknown as DeskThread)
    vi.mocked(deskQuestions.list).mockResolvedValue([q, { ...other, workspace_id: 2 }])
    shown(make, true)
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionList"]')).not.toBeNull())
    expect(within(list()).getByText('Should I tag the release?')).toBeInTheDocument()
    await vi.waitFor(() => expect(make).toHaveBeenCalledWith(2))
    const row = within(list()).getByText('Should I tag the release?').closest('li') as HTMLElement
    await user.click(within(row).getByRole('button', { name: 'Reply here' }))
    await user.type(within(row).getByRole('textbox'), 'yes')
    await user.click(within(row).getByRole('button', { name: 'Send reply' }))
    await vi.waitFor(() => expect(sends[2]).toHaveBeenCalledWith('yes', null, 5))
    expect(sends[1]).not.toHaveBeenCalled()
  })
  it('shows a question with options like a decision: numbered, the recommendation marked, keys and Cmd+Enter', async () => {
    const user = userEvent.setup()
    const send = vi.fn(async () => true)
    const make = vi.fn(() => ({ send }) as unknown as DeskThread)
    const shaped = { ...q, text: 'Close lane 841?', options: ['Close it', 'Keep it open', 'Narrow it to game/ui'], recommendation: 'Close it', auto: true }
    vi.mocked(deskQuestions.list).mockResolvedValue([shaped])
    shown(make)
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionCard"]')).not.toBeNull())
    const card = document.querySelector('[data-component="QuestionCard"]') as HTMLElement
    expect(within(card).getByRole('heading', { name: 'Close lane 841?' })).toBeInTheDocument()
    expect(card.textContent).toContain('recorded by Shepherd')
    const radios = within(card).getAllByRole('radio')
    expect(radios.map((r) => r.textContent)).toEqual(['1Close itrecommended', '2Keep it open', '3Narrow it to game/ui'])
    expect(radios[0]).toHaveClass('is-recommended')
    // 2 picks the second option; it does not send.
    await user.keyboard('2')
    expect(radios[1]).toHaveAttribute('aria-checked', 'true')
    expect(send).not.toHaveBeenCalled()
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    await vi.waitFor(() => expect(send).toHaveBeenCalledWith('Keep it open', null, 4))
  })
  it('sends the person\'s own words over a picked option', async () => {
    const user = userEvent.setup()
    const send = vi.fn(async () => true)
    const make = vi.fn(() => ({ send }) as unknown as DeskThread)
    vi.mocked(deskQuestions.list).mockResolvedValue([{ ...q, options: ['main', 'dev'], recommendation: 'dev, since main is the release branch' }])
    shown(make)
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionCard"]')).not.toBeNull())
    const card = document.querySelector('[data-component="QuestionCard"]') as HTMLElement
    // A recommendation that is not an option is said in words.
    expect(card.textContent).toContain('dev, since main is the release branch')
    await user.click(within(card).getByRole('radio', { name: /main/ }))
    await user.type(within(card).getByRole('textbox', { name: /Your own answer/ }), 'the hotfix branch')
    await user.click(within(card).getByRole('button', { name: 'Send answer' }))
    await vi.waitFor(() => expect(send).toHaveBeenCalledWith('the hotfix branch', null, 4))
  })
  it('hands the inspector on to the next waiting item once the last question is cleared', async () => {
    const user = userEvent.setup()
    vi.mocked(advanceFrom).mockClear()
    vi.mocked(deskQuestions.skip).mockResolvedValue(undefined as never)
    vi.mocked(deskQuestions.list).mockResolvedValueOnce([q, other]).mockResolvedValueOnce([other]).mockResolvedValue([])
    shown()
    await vi.waitFor(() => expect(document.querySelector('[data-component="QuestionList"]')).not.toBeNull())
    const rowOf = (t: string) => within(list()).getByText(t).closest('li') as HTMLElement
    await user.click(within(rowOf('Which branch should I cut from?')).getByRole('button', { name: 'Skip' }))
    expect(advanceFrom).not.toHaveBeenCalled()
    await user.click(within(rowOf('Should I tag the release?')).getByRole('button', { name: 'Skip' }))
    await vi.waitFor(() => expect(advanceFrom).toHaveBeenCalledTimes(1))
  })
})
