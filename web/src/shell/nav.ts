import { href, POLICY_SECTIONS, type Route, type SettingsSection } from '../router'
import { attentionOf, inboxCount } from '../state/attention'
import type { Waiting } from '../api/types'
import type { IconName } from '../ui/icons'

export type NavKey = 'inbox' | 'chat' | 'board' | 'next' | 'artifacts' | 'runs' | 'workers' | 'timeline' | 'history' | 'files' | 'groups' | 'usage' | 'settings' | 'status'

export interface NavItem {
  key: NavKey
  label: string
  /** The view's icon, in the sidebar and the palette. Icons name views; statuses keep their glyphs. */
  icon: IconName
  to: () => string
  /** True when the route belongs under this entry. */
  current: (r: Route) => boolean
  /** Optional count badge; the tone for the Badge component. */
  count?: number
  countTone?: 'neutral' | 'attention' | 'bad' | 'ok'
  /** Sub-pages, listed under the entry while one of them is open, some under a heading. */
  children?: SubEntry[]
}

/** A sub-page of an entry: Settings' General, Repos, Workers and the rest. */
export interface SubItem {
  key: string
  label: string
  to: () => string
  current: (r: Route) => boolean
  /** The page's icon in the palette, for the policy pages that were top-level views. */
  icon?: IconName
}

/** Sub-pages listed together under a heading: Settings' Policy. */
export interface SubGroup {
  heading: string
  items: SubItem[]
}

export type SubEntry = SubItem | SubGroup

export const isSubGroup = (e: SubEntry): e is SubGroup => 'heading' in e

/** Every sub-page of an entry, headings flattened away, in the sidebar's order. */
export function subPages(it: Pick<NavItem, 'children'>): SubItem[] {
  return (it.children ?? []).flatMap((e) => (isSubGroup(e) ? e.items : [e]))
}

/** Settings' sub-pages, by section, with their sidebar names. */
export const SETTINGS_LABELS: Record<SettingsSection, string> = {
  general: 'General',
  tenant: 'Tenant',
  agents: 'Agents',
  workers: 'Workers',
  users: 'Users',
  rules: 'Rules',
  classifiers: 'Classifiers',
  guardrails: 'Guardrails',
  merging: 'Review bots and merging',
  repos: 'Repos',
  groups: 'Group config',
}

/** The policy pages keep the icons they had as top-level views, for the palette. */
const SETTINGS_ICONS: Partial<Record<SettingsSection, IconName>> = {
  rules: 'rules',
  classifiers: 'classifiers',
  guardrails: 'guardrails',
  merging: 'reviewbots',
}

const settingsPage = (s: SettingsSection): SubItem => ({
  key: s,
  label: SETTINGS_LABELS[s],
  to: () => href.settingsPage(s),
  current: (r) => r.page === 'settings' && r.section === s,
  ...(SETTINGS_ICONS[s] ? { icon: SETTINGS_ICONS[s] } : {}),
})

/** Settings' sub-pages in the sidebar's order, the policy pages under their heading. */
const SETTINGS_CHILDREN: SubEntry[] = [
  ...(['general', 'tenant', 'agents', 'workers', 'users'] as const).map(settingsPage),
  { heading: 'Policy', items: POLICY_SECTIONS.map(settingsPage) },
  ...(['repos', 'groups'] as const).map(settingsPage),
]

export interface NavGroup {
  name: string
  /** The section's label over its entries in the sidebar; the first group has none. */
  label?: string
  items: NavItem[]
}

/**
 * The sidebar's entries, in the plan's sections: Inbox and Conversation, then Work, Watch and
 * Settings. Pages that do not exist yet are left out. Rules, Classifiers, Guardrails and Review
 * bots are Settings' sub-pages, under its Policy heading.
 */
export const NAV: NavGroup[] = [
  {
    name: 'Primary',
    items: [
      { key: 'inbox', label: 'Inbox', icon: 'inbox', to: () => href.inbox(), current: (r) => r.page === 'inbox' },
      { key: 'chat', label: 'Conversation', icon: 'chat', to: () => href.chat(), current: (r) => r.page === 'chat' },
    ],
  },
  {
    name: 'Work',
    label: 'Work',
    items: [
      { key: 'board', label: 'Board', icon: 'board', to: () => href.board(), current: (r) => r.page === 'board' || r.page === 'lane' || r.page === 'worker-lane' },
      { key: 'next', label: 'Next up', icon: 'next', to: () => href.next(), current: (r) => r.page === 'next' },
      {
        key: 'groups',
        label: 'Groups',
        icon: 'groups',
        to: () => href.groups(),
        current: (r) => r.page === 'groups' || r.page === 'group' || r.page === 'unassigned',
      },
      // A repo's files on this daemon are under Files; on a worker, under Workers.
      { key: 'files', label: 'Files', icon: 'files', to: () => href.files(), current: (r) => r.page === 'files' || (r.page === 'repo-files' && !r.worker) },
      { key: 'runs', label: 'Runs', icon: 'runs', to: () => href.runs(), current: (r) => r.page === 'runs' || r.page === 'log' || r.page === 'worker-log' },
      { key: 'artifacts', label: 'Artifacts', icon: 'artifacts', to: () => href.artifacts(), current: (r) => r.page === 'artifacts' },
    ],
  },
  {
    name: 'Watch',
    label: 'Watch',
    items: [
      { key: 'workers', label: 'Workers', icon: 'workers', to: () => href.workers(), current: (r) => r.page === 'workers' || r.page === 'worker' || (r.page === 'repo-files' && Boolean(r.worker)) },
      { key: 'timeline', label: 'Timeline', icon: 'timeline', to: () => href.timeline(), current: (r) => r.page === 'timeline' },
      { key: 'history', label: 'History', icon: 'history', to: () => href.history(), current: (r) => r.page === 'history' },
      { key: 'usage', label: 'Usage', icon: 'usage', to: () => href.usage(), current: (r) => r.page === 'usage' },
    ],
  },
  {
    name: 'Settings',
    items: [
      { key: 'settings', label: 'Settings', icon: 'settings', to: () => href.settings(), current: (r) => r.page === 'settings', children: SETTINGS_CHILDREN },
      { key: 'status', label: 'Status', icon: 'status', to: () => href.status(), current: (r) => r.page === 'status' },
    ],
  },
]

/** The count beside each entry, all read from the one attention list. */
export function navCounts(w: Waiting | null): Partial<Record<NavKey, number>> {
  return { inbox: inboxCount(w), next: attentionOf(w, 'next').length, board: 0 }
}

/** What a count means, for the badge's accessible name. */
export const COUNT_LABEL: Partial<Record<NavKey, string>> = {
  inbox: 'waiting on you',
  next: 'waiting on your approval',
  board: 'lanes broken',
}

export function currentItem(r: Route): NavItem | undefined {
  return NAV.flatMap((g) => g.items).find((i) => i.current(r))
}
