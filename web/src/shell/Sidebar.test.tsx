import { render, screen, within } from '@testing-library/react'
import { parse } from '../router'
import { Sidebar } from './Sidebar'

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
