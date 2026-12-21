import { render, screen, within } from '@testing-library/react'
import { parse } from '../router'
import { Sidebar, revealTop } from './Sidebar'

vi.mock('../components/KeepGoing', async (orig) => ({ ...(await orig<object>()), KeepGoing: () => null }))

const side = (hash: string, rail = false) =>
  render(<Sidebar route={parse(hash)} waiting={null} workspaces={[]} footer={null} boardBroken={0} rail={rail} />)

describe('Sidebar settings pages', () => {
  it('lists Settings’ sub-pages under it while one is open, marking the one shown', () => {
    side('#/settings/workers')
    const sub = screen.getByRole('list', { name: 'Settings pages' })
    expect(within(sub).getAllByRole('link').map((a) => a.textContent)).toEqual([
      'General', 'Tenant', 'Agents', 'Workers', 'Users', 'Rules', 'Classifiers', 'Guardrails', 'Review bots and merging', 'Repos', 'Group config',
    ])
    expect(within(sub).getByRole('link', { name: 'Workers' })).toHaveAttribute('aria-current', 'page')
    expect(within(sub).getByRole('link', { name: 'General' })).toHaveAttribute('href', '#/settings/general')
  })

  it('lists the policy pages under a Policy heading, marking the one shown', () => {
    side('#/settings/guardrails')
    const policy = screen.getByRole('list', { name: 'Policy' })
    expect(within(policy).getAllByRole('link').map((a) => a.textContent)).toEqual(['Rules', 'Classifiers', 'Guardrails', 'Review bots and merging'])
    expect(within(policy).getByRole('link', { name: 'Guardrails' })).toHaveAttribute('aria-current', 'page')
    expect(within(policy).getByRole('link', { name: 'Rules' })).toHaveAttribute('href', '#/settings/rules')
    expect(screen.getByRole('link', { name: 'Settings' })).toHaveAttribute('aria-current', 'page')
  })

  it('labels the Work and Watch sections, and only once in the nav', () => {
    side('#/board')
    expect(screen.getByRole('group', { name: 'Work' })).toBeInTheDocument()
    expect(within(screen.getByRole('group', { name: 'Watch' })).getAllByRole('link').map((a) => a.textContent)).toEqual(['Workers', 'Timeline', 'History', 'Usage'])
    expect(screen.queryByRole('link', { name: /^Review bots/ })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Rules' })).toBeNull()
  })

  it('marks Work, Files on a repo’s file pages here, and Workers on a worker’s', () => {
    side('#/repos/api/files/docs/a.md?view=history')
    expect(screen.getByRole('link', { name: 'Files' })).toHaveAttribute('aria-current', 'page')
    side('#/workers/laptop/repos/api/files/')
    expect(screen.getAllByRole('link', { name: 'Workers' }).at(-1)).toHaveAttribute('aria-current', 'page')
  })

  it('keeps them folded away on another page, and in the icon rail', () => {
    side('#/board')
    expect(screen.queryByRole('list', { name: 'Settings pages' })).toBeNull()
    side('#/settings/general', true)
    expect(screen.queryByRole('list', { name: 'Settings pages' })).toBeNull()
  })
})

describe('revealTop', () => {
  // A nav 300 tall; Settings at 500 to 530, its eight sub-pages to 730, the current one at 650 to 674.
  const group = { top: 500, bottom: 730 }
  const cur = { top: 650, bottom: 674 }

  it('scrolls the whole open group into view when it fits, ending at its last sub-page', () => {
    expect(revealTop(0, 300, group, cur)).toBe(430)
  })

  it('leaves the nav where it is when the group is already in view', () => {
    expect(revealTop(460, 300, group, cur)).toBe(460)
  })

  it('brings the group down from above to its first line', () => {
    expect(revealTop(600, 300, group, cur)).toBe(500)
  })

  it('shows the current sub-page when the group is taller than the nav', () => {
    expect(revealTop(0, 150, group, cur)).toBe(524)
    expect(revealTop(700, 150, group, cur)).toBe(650)
  })
})
