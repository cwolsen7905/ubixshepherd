import { render, screen, within } from '@testing-library/react'
import { labelsByReply, MANY_GROUPS, repoShort, TurnLabelChips } from './labels'

describe('TurnLabelChips', () => {
  it('links each group, repo, lane and worker to its page', () => {
    render(
      <TurnLabelChips
        labels={{
          groups: ['shop'],
          repos: [{ name: 'app' }, { name: 'gitlab.example.com/acme/game', worker: 'laptop' }],
          lanes: [{ id: 4, name: 'feat/login', repo: 'app' }, { id: 9, name: 'feat/ui', repo: 'gitlab.example.com/acme/game', worker: 'laptop' }, { name: 'feat/new', repo: 'app' }],
          workers: ['laptop'],
        }}
      />,
    )
    const row = screen.getByLabelText('What this reply is about')
    expect(row).toHaveAttribute('data-component', 'TurnLabels')
    expect(within(row).getByRole('link', { name: 'shop' })).toHaveAttribute('href', '#/groups/shop')
    expect(within(row).getByRole('link', { name: 'app' })).toHaveAttribute('href', '#/repos/app/files/')
    expect(within(row).getByRole('link', { name: 'game' })).toHaveAttribute('href', '#/workers/laptop/repos/gitlab.example.com%2Facme%2Fgame/files/')
    expect(within(row).getByRole('link', { name: 'feat/login' })).toHaveAttribute('href', '#/lanes/4')
    expect(within(row).getByRole('link', { name: 'feat/ui' })).toHaveAttribute('href', '#/workers/laptop/lanes/9')
    // A lane Shepherd did not know is named, without a link.
    expect(within(row).getByText('feat/new').tagName).toBe('SPAN')
    expect(within(row).getByRole('link', { name: 'on laptop' })).toHaveAttribute('href', '#/workers/laptop')
  })
  it('folds many groups to a count', () => {
    const groups = Array.from({ length: MANY_GROUPS }, (_, i) => `g${i}`)
    render(<TurnLabelChips labels={{ groups }} />)
    const chip = screen.getByRole('link', { name: `${MANY_GROUPS} groups` })
    expect(chip).toHaveAttribute('href', '#/groups')
    expect(chip).toHaveAttribute('title', groups.join(', '))
  })
  it('shows nothing for a turn that touched nothing', () => {
    const { container } = render(<TurnLabelChips labels={{}} />)
    expect(container).toBeEmptyDOMElement()
  })
})

describe('labelsByReply', () => {
  it('puts a turn\'s labels on its last reply only', () => {
    const labels = { repos: [{ name: 'app' }] }
    const got = labelsByReply([
      { seq: 1, kind: 'user', turn: 1 },
      { seq: 2, kind: 'assistant', turn: 1 },
      { seq: 3, kind: 'assistant', turn: 1 },
      { seq: 4, kind: 'turn_end', turn: 1, labels },
      { seq: 5, kind: 'user', turn: 5 },
      { seq: 6, kind: 'assistant', turn: 5 },
      { seq: 7, kind: 'turn_end', turn: 5 },
    ])
    expect([...got.entries()]).toEqual([[3, labels]])
  })
  it('names a repo by the last part of its origin', () => {
    expect(repoShort('gitlab.example.com/acme/game.git')).toBe('game')
    expect(repoShort('app')).toBe('app')
  })
})
