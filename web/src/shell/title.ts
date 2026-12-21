import { POLICY_SECTIONS, type Route } from '../router'
import { currentItem, SETTINGS_LABELS } from './nav'

/** What the page bar names the route: the page's own subject where it has one, else its nav entry. */
export function pageTitle(route: Route, lanes: readonly { id: number; name: string }[] = []): string {
  switch (route.page) {
    case 'lane':
      return lanes.find((l) => l.id === route.id)?.name ?? `Lane ${route.id}`
    case 'log':
      return `Run ${route.run} log`
    case 'worker-lane':
      return `Lane ${route.id} on ${route.worker}`
    case 'worker-log':
      return `Run ${route.run} log on ${route.worker}`
    case 'repo-files':
      return `${route.repo}${route.path ? `/${route.path.replace(/\/+$/, '')}` : ''}${route.worker ? ` on ${route.worker}` : ''}`
    case 'worker':
      return route.name
    case 'group':
      return route.name
    case 'unassigned':
      return 'Ungrouped'
    case 'status':
      return 'Status'
    case 'settings':
      // A policy page was a view of its own, and is still named for itself.
      return (POLICY_SECTIONS as readonly string[]).includes(route.section) ? SETTINGS_LABELS[route.section] : 'Settings'
    case 'kit':
      return 'Kit'
    case 'missing':
      return 'Not found'
    default:
      return currentItem(route)?.label ?? ''
  }
}
