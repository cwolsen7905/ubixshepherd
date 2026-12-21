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
    expect(within(sub).getAllByRole('link').map((a) => a.textContent)).toEqual(['General', 'Tenant', 'Groups', 'Repos', 'Agents', 'Workers', 'Users', 'Review bots and merging'])
    expect(within(sub).getByRole('link', { name: 'Workers' })).toHaveAttribute('aria-current', 'page')
    expect(within(sub).getByRole('link', { name: 'General' })).toHaveAttribute('href', '#/settings/general')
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
