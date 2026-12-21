// Hash routes, so the app needs nothing from the server that serves it.
import { useEffect, useRef, useState, useSyncExternalStore } from 'react'

/** The time filter on the history views. */
export type Range = 'today' | 'week'

/** The usage page's range: three presets and a custom pair of days. */
export type UsageRange = 'today' | 'week' | 'month' | 'custom'

/** The timeline's range: since local midnight, the last 24 hours, or the last 7 days. */
export type TimelineRange = 'today' | '24h' | 'week'

/**
 * What the inspector shows: `open=decision:5`, `open=lane:4/changes`, `open=run:17/log`. A
 * trailing `/full` (`open=lane:4/changes/full`) is the same view across the whole width, with a
 * back arrow; `mr:N` is the merge request of lane N. `@name` after the id (`open=lane:4@work`)
 * is an item on that worker, by the worker's own id: ids are per daemon, so lane 4 and
 * lane 4@work are different lanes.
 */
export type Open = { kind: string; id: number; tab?: string; full?: boolean; worker?: string }

/** The kinds the inspector can hold. A bare unknown kind is ignored rather than shown. */
export const OPEN_KINDS = ['decision', 'question', 'request', 'next', 'lane', 'run', 'topic', 'artifact', 'mr', 'repo', 'signin', 'worker'] as const

/**
 * The Sign in panel for an agent CLI: `open=signin:1/claude`. The id is always 1 (an agent has
 * a name, not a number); the tab names the agent.
 */
export const signInOpen = (agent: string): Open => ({ kind: 'signin', id: 1, tab: agent })

/**
 * Settings' sub-pages, in the sidebar's order: each its own route, `#/settings/<section>`.
 * `merging` is review bots and merge rules; `groups` is the groups' configuration (the Groups
 * view of their work stays at `#/groups`).
 */
export const SETTINGS_SECTIONS = ['general', 'tenant', 'agents', 'workers', 'users', 'rules', 'classifiers', 'guardrails', 'merging', 'repos', 'groups'] as const
export type SettingsSection = (typeof SETTINGS_SECTIONS)[number]

/** The sub-pages under Settings' Policy heading: what agents may do and who merges. */
export const POLICY_SECTIONS = ['rules', 'classifiers', 'guardrails', 'merging'] as const satisfies readonly SettingsSection[]

/** The policy pages' old top-level addresses, and the sub-page each now is. */
const MOVED_TO_SETTINGS: Record<string, SettingsSection> = {
  '/rules': 'rules',
  '/classifiers': 'classifiers',
  '/guardrails': 'guardrails',
  '/review-bots': 'merging',
}

/**
 * The sub-page a field editor's scope lives on: a repo's profile and the defaults under
 * Repos, a group under Groups, the desk and OpenCode under Agents, and the daemon and chat
 * under General.
 */
export function sectionOfScope(scope: string | undefined): SettingsSection {
  if (!scope) return 'general'
  if (scope === 'defaults' || scope.startsWith('repo:')) return 'repos'
  if (scope === 'new-group' || scope.startsWith('group:')) return 'groups'
  if (scope === 'opencode' || scope === 'desk') return 'agents'
  return 'general'
}

/** A worker's name, as the controller allows it. */
const WORKER_NAME = /^[a-z0-9][a-z0-9-]{0,31}$/

type Page =
  | { page: 'board'; range?: Range }
  | { page: 'runs'; range?: Range; agent?: string; lane?: number }
  | { page: 'inbox'; kind?: string }
  | { page: 'usage'; range?: UsageRange; from?: string; to?: string }
  | { page: 'timeline'; range?: TimelineRange; agent?: string }
  | { page: 'next'; focus?: number }
  | { page: 'artifacts'; repo?: number; lane?: number; run?: number; topic?: number }
  | { page: 'history'; kind?: string; group?: string; q?: string }
  | { page: 'files'; repo?: number; lane?: number; ref?: string }
  | { page: 'groups' }
  | { page: 'group'; name: string }
  | { page: 'unassigned' }
  | { page: 'chat' }
  | { page: 'status' }
  | { page: 'settings'; section: SettingsSection; scope?: string }
  | { page: 'lane'; id: number }
  | { page: 'log'; run: number }
  /** The controller's workers, and one worker's page. */
  | { page: 'workers' }
  | { page: 'worker'; name: string }
  /** A worker's lane and a worker's run, by the worker's own ids. */
  | { page: 'worker-lane'; worker: string; id: number }
  | { page: 'worker-log'; worker: string; run: number }
  /** A repo's files, here or on a worker (docs/repo-files.md): a trailing "/" in `path` marks a directory. */
  | ({ page: 'repo-files' } & RepoFilesTarget)
  | { page: 'kit' }
  | { page: 'missing'; path: string }

/** Where the file pages read: the repo by name, a path in it, and the ref or lane to read at. */
export interface RepoFilesTarget {
  repo: string
  path: string
  ref?: string
  lane?: string
  workspace?: string
  worker?: string
  /** `L`: the lines a file view marks, "12" or "12-20". */
  line?: string
  /** `view`: the path's history, or a search of the repo under it, instead of its contents. */
  view?: 'history' | 'search'
  /** `q`: what the search looks for. */
  q?: string
}

/** Every route can carry an open inspector item. */
export type Route = Page & { open?: Open }

/** Reads an `open=` value, or undefined when it is not `kind:id[/tab]` of a known kind. */
export function parseOpen(v: string | null | undefined): Open | undefined {
  const m = /^([a-z]+):(\d+)(?:@([a-z0-9][a-z0-9-]{0,31}))?(?:\/(?!full(?:\/|$))([a-z0-9-]+))?(\/full)?$/.exec(v ?? '')
  if (!m || !(OPEN_KINDS as readonly string[]).includes(m[1] as string)) return undefined
  const id = Number(m[2])
  if (!Number.isSafeInteger(id) || id <= 0) return undefined
  // A repo is opened only on a worker, to open a lane there; a worker is named by its own name.
  if ((m[1] === 'repo' || m[1] === 'worker') && !m[3]) return undefined
  return { kind: m[1] as string, id, ...(m[3] ? { worker: m[3] } : {}), ...(m[4] ? { tab: m[4] } : {}), ...(m[5] ? { full: true } : {}) }
}

export function formatOpen(o: Open): string {
  return `${o.kind}:${o.id}${o.worker ? `@${o.worker}` : ''}${o.tab ? `/${o.tab}` : ''}${o.full ? '/full' : ''}`
}

/** `hash` with its `open=` set, or removed when `o` is undefined. Other parameters are kept. */
export function withOpen(hash: string, o: Open | undefined): string {
  const bare = hash.replace(/^#/, '') || '/'
  const [path = '/', query = ''] = bare.split('?')
  const q = new URLSearchParams(query)
  if (o) q.set('open', formatOpen(o))
  else q.delete('open')
  return q.size ? `#${path}?${q}` : `#${path}`
}

/**
 * The hash the app shows for `hash`: the old Decisions page lives on as the Inbox filtered
 * to decisions, and `?d=` becomes an open inspector item. Groups were called projects:
 * `#/projects` and `#/projects/<name>` go to Groups, and History's `project` filter is
 * its `group` filter, for one release. Rules, Classifiers, Guardrails and Review bots were
 * top-level pages: they are Settings' policy sub-pages now, and their old addresses go there.
 */
export function canonical(hash: string): string {
  const bare = hash.replace(/^#/, '')
  const [path = '', query = ''] = bare.split('?')
  const moved = MOVED_TO_SETTINGS[path]
  if (moved) return `#/settings/${moved}${query ? `?${query}` : ''}`
  // Settings was one page: `#/settings` goes to the sub-page its scope is on, General
  // without one. A group's scope was a project's, for one release.
  if (path === '/settings' || path.startsWith('/settings/')) {
    const q = new URLSearchParams(query)
    const scope = q.get('scope')
    if (scope) {
      const fixed = scope.replace(/^project:/, 'group:').replace(/^new-project$/, 'new-group')
      if (fixed !== scope) q.set('scope', fixed)
    }
    if (path === '/settings') return `#/settings/${sectionOfScope(q.get('scope') ?? undefined)}${q.size ? `?${q}` : ''}`
    if (scope && q.get('scope') !== scope) return `#${path}?${q}`
    return hash
  }
  if (path === '/projects' || path.startsWith('/projects/')) return `#/groups${path.slice('/projects'.length)}${query ? `?${query}` : ''}`
  if (path === '/history' && new URLSearchParams(query).has('project')) {
    const q = new URLSearchParams(query)
    if (!q.has('group')) q.set('group', q.get('project') as string)
    q.delete('project')
    return `#/history?${q}`
  }
  if (path !== '/decisions') return hash
  const q = new URLSearchParams(query)
  const d = Number(q.get('d'))
  const out = new URLSearchParams({ kind: 'decision' })
  const open = q.get('open') ?? (d > 0 ? `decision:${d}` : '')
  if (open) out.set('open', open)
  return `#/inbox?${out}`
}

export function parse(hash: string): Route {
  hash = canonical(hash)
  const route = parsePage(hash)
  const open = parseOpen(new URLSearchParams(hash.split('?')[1] ?? '').get('open'))
  return open ? { ...route, open } : route
}

function parsePage(hash: string): Page {
  const [path = '/', query = ''] = (hash.replace(/^#/, '') || '/').split('?')
  const q = new URLSearchParams(query)
  const range = q.get('range') === 'week' ? 'week' : q.get('range') === 'today' ? 'today' : undefined
  if (path === '/') return { page: 'chat' }
  if (path === '/board') return range ? { page: 'board', range } : { page: 'board' }
  if (path === '/runs') {
    const lane = Number(q.get('lane'))
    return {
      page: 'runs',
      ...(range ? { range } : {}),
      ...(q.get('agent') ? { agent: q.get('agent') as string } : {}),
      ...(lane > 0 ? { lane } : {}),
    }
  }
  if (path === '/inbox') return q.get('kind') ? { page: 'inbox', kind: q.get('kind') as string } : { page: 'inbox' }
  if (path === '/usage') {
    const r = q.get('range')
    const usageRange = r === 'today' || r === 'week' || r === 'month' || r === 'custom' ? r : undefined
    const day = /^\d{4}-\d{2}-\d{2}$/
    const from = q.get('from') ?? ''
    const to = q.get('to') ?? ''
    return {
      page: 'usage',
      ...(usageRange ? { range: usageRange } : {}),
      ...(usageRange === 'custom' && day.test(from) ? { from } : {}),
      ...(usageRange === 'custom' && day.test(to) ? { to } : {}),
    }
  }
  if (path === '/timeline') {
    const r = q.get('range')
    const tr = r === 'today' || r === '24h' || r === 'week' ? r : undefined
    return { page: 'timeline', ...(tr ? { range: tr } : {}), ...(q.get('agent') ? { agent: q.get('agent') as string } : {}) }
  }
  let m: RegExpExecArray | null
  if (path === '/groups') return { page: 'groups' }
  if (path === '/unassigned') return { page: 'unassigned' }
  m = /^\/groups\/(.+)$/.exec(path)
  if (m) {
    try {
      return { page: 'group', name: decodeURIComponent(m[1] as string) }
    } catch {
      return { page: 'missing', path }
    }
  }
  if (path === '/next') {
    const item = Number(q.get('item'))
    return item > 0 ? { page: 'next', focus: item } : { page: 'next' }
  }
  if (path === '/artifacts') {
    const n = (k: string) => {
      const v = Number(q.get(k))
      return Number.isSafeInteger(v) && v > 0 ? v : 0
    }
    const [repo, lane, run, topic] = [n('repo'), n('lane'), n('run'), n('topic')]
    return {
      page: 'artifacts',
      ...(repo ? { repo } : {}),
      ...(lane ? { lane } : {}),
      ...(run ? { run } : {}),
      ...(topic ? { topic } : {}),
    }
  }
  if (path === '/history') {
    return {
      page: 'history',
      ...(q.get('kind') ? { kind: q.get('kind') as string } : {}),
      ...(q.get('group') ? { group: q.get('group') as string } : {}),
      ...(q.get('q') ? { q: q.get('q') as string } : {}),
    }
  }
  if (path === '/files') {
    const n = (k: string) => {
      const v = Number(q.get(k))
      return Number.isSafeInteger(v) && v > 0 ? v : 0
    }
    const [repo, lane] = [n('repo'), n('lane')]
    return {
      page: 'files',
      ...(repo ? { repo } : {}),
      ...(lane ? { lane } : {}),
      ...(q.get('ref') ? { ref: q.get('ref') as string } : {}),
    }
  }
  if (path === '/chat') return { page: 'chat' }
  if (path === '/status') return { page: 'status' }
  m = /^\/settings\/([a-z]+)$/.exec(path)
  if (m && (SETTINGS_SECTIONS as readonly string[]).includes(m[1] as string)) {
    const scope = q.get('scope')
    return { page: 'settings', section: m[1] as SettingsSection, ...(scope ? { scope } : {}) }
  }
  m = /^\/lanes\/(\d+)$/.exec(path)
  if (m) return { page: 'lane', id: Number(m[1]) }
  m = /^\/runs\/(\d+)\/log$/.exec(path)
  if (m) return { page: 'log', run: Number(m[1]) }
  if (path === '/workers') return { page: 'workers' }
  m = /^\/workers\/([^/]+)$/.exec(path)
  if (m && WORKER_NAME.test(m[1] as string)) return { page: 'worker', name: m[1] as string }
  m = /^\/workers\/([^/]+)\/(lanes|runs)\/(\d+)(\/log)?$/.exec(path)
  if (m && WORKER_NAME.test(m[1] as string) && Number(m[3]) > 0 && (m[2] === 'lanes') === !m[4]) {
    return m[2] === 'lanes' ? { page: 'worker-lane', worker: m[1] as string, id: Number(m[3]) } : { page: 'worker-log', worker: m[1] as string, run: Number(m[3]) }
  }
  m = /^(?:\/workers\/([^/]+))?\/repos\/([^/]+)\/files(?:\/(.*))?$/.exec(path)
  if (m && (m[1] === undefined || WORKER_NAME.test(m[1]))) {
    try {
      const repo = decodeURIComponent(m[2] as string)
      const p = (m[3] ?? '').split('/').map(decodeURIComponent).join('/')
      const opt = (k: string) => (q.get(k) ? { [k]: q.get(k) as string } : {})
      const view = q.get('view')
      const line = q.get('L') ?? ''
      return {
        page: 'repo-files', repo, path: p, ...opt('ref'), ...opt('lane'), ...opt('workspace'), ...opt('q'),
        ...(view === 'history' || view === 'search' ? { view } : {}),
        ...(/^\d{1,7}(-\d{1,7})?$/.test(line) ? { line } : {}),
        ...(m[1] ? { worker: m[1] } : {}),
      }
    } catch {
      return { page: 'missing', path }
    }
  }
  if (path === '/kit' && import.meta.env.DEV) return { page: 'kit' }
  return { page: 'missing', path }
}

export const href = {
  board: (range?: Range) => (range ? `#/board?range=${range}` : '#/board'),
  runs: (o: { range?: Range; agent?: string; lane?: number } = {}) => {
    const q = new URLSearchParams()
    if (o.range) q.set('range', o.range)
    if (o.agent) q.set('agent', o.agent)
    if (o.lane) q.set('lane', String(o.lane))
    return q.size ? `#/runs?${q}` : '#/runs'
  },
  inbox: (kind?: string) => (kind ? `#/inbox?kind=${encodeURIComponent(kind)}` : '#/inbox'),
  /** Old links keep working: `#/decisions` redirects to the Inbox. */
  decisions: (focus?: number) => (focus ? `#/decisions?d=${focus}` : '#/decisions'),
  /** Review bots live on Settings' Review bots and merging sub-page. */
  reviewbots: () => '#/settings/merging',
  usage: (o: { range?: UsageRange; from?: string; to?: string } = {}) => {
    const q = new URLSearchParams()
    if (o.range) q.set('range', o.range)
    if (o.range === 'custom') {
      if (o.from) q.set('from', o.from)
      if (o.to) q.set('to', o.to)
    }
    return q.size ? `#/usage?${q}` : '#/usage'
  },
  timeline: (o: { range?: TimelineRange; agent?: string } = {}) => {
    const q = new URLSearchParams()
    if (o.range) q.set('range', o.range)
    if (o.agent) q.set('agent', o.agent)
    return q.size ? `#/timeline?${q}` : '#/timeline'
  },
  artifacts: (o: { repo?: number; lane?: number; run?: number; topic?: number } = {}) => {
    const q = new URLSearchParams()
    for (const k of ['repo', 'lane', 'run', 'topic'] as const) if (o[k]) q.set(k, String(o[k]))
    return q.size ? `#/artifacts?${q}` : '#/artifacts'
  },
  history: (o: { kind?: string; group?: string; q?: string } = {}) => {
    const q = new URLSearchParams()
    for (const k of ['kind', 'group', 'q'] as const) if (o[k]) q.set(k, o[k] as string)
    return q.size ? `#/history?${q}` : '#/history'
  },
  /** A repo's files: `lane` is the lane whose worktree is read, `ref` a branch, tag or sha instead. */
  files: (o: { repo?: number; lane?: number; ref?: string } = {}) => {
    const q = new URLSearchParams()
    if (o.repo) q.set('repo', String(o.repo))
    if (o.lane) q.set('lane', String(o.lane))
    if (o.ref) q.set('ref', o.ref)
    return q.size ? `#/files?${q}` : '#/files'
  },
  rules: () => '#/settings/rules',
  classifiers: () => '#/settings/classifiers',
  guardrails: () => '#/settings/guardrails',
  groups: () => '#/groups',
  group: (name: string) => `#/groups/${encodeURIComponent(name)}`,
  unassigned: () => '#/unassigned',
  next: (item?: number) => (item ? `#/next?item=${item}` : '#/next'),
  chat: () => '#/',
  status: () => '#/status',
  /** A field editor's scope, on the sub-page it lives on; with none, General. */
  settings: (scope?: string) => (scope ? `#/settings/${sectionOfScope(scope)}?scope=${encodeURIComponent(scope)}` : '#/settings/general'),
  /** A settings sub-page, with a scope of its field editor when given. */
  settingsPage: (section: SettingsSection, scope?: string) => (scope ? `#/settings/${section}?scope=${encodeURIComponent(scope)}` : `#/settings/${section}`),
  lane: (id: number) => `#/lanes/${id}`,
  log: (run: number) => `#/runs/${run}/log`,
  workers: () => '#/workers',
  worker: (name: string) => `#/workers/${name}`,
  /** A worker's lane and run pages: the id is the worker's own. */
  workerLane: (worker: string, id: number) => `#/workers/${worker}/lanes/${id}`,
  workerLog: (worker: string, run: number) => `#/workers/${worker}/runs/${run}/log`,
  /** A repo's files: `#/repos/<repo>/files/<path>`, or under `#/workers/<name>` for a worker's repo. */
  repoFiles: (t: Omit<RepoFilesTarget, 'path'> & { path?: string }) => {
    const q = new URLSearchParams()
    for (const k of ['ref', 'lane', 'workspace', 'view', 'q'] as const) if (t[k]) q.set(k, t[k] as string)
    if (t.line) q.set('L', t.line)
    const p = (t.path ?? '').split('/').map(encodeURIComponent).join('/')
    return `#${t.worker ? `/workers/${t.worker}` : ''}/repos/${encodeURIComponent(t.repo)}/files/${p}${q.size ? `?${q}` : ''}`
  },
}

function subscribe(fn: () => void) {
  window.addEventListener('hashchange', fn)
  return () => window.removeEventListener('hashchange', fn)
}

export function useRoute(): Route {
  const hash = useSyncExternalStore(subscribe, () => window.location.hash)
  // Replace, not push: Back must not return to the address that redirected.
  useEffect(() => {
    const to = canonical(hash)
    if (to !== hash) window.history.replaceState(null, '', to)
  }, [hash])
  return parse(hash)
}

export function go(to: string) {
  window.location.hash = to.replace(/^#/, '')
}

let refocusCount = 0
const refocusSubs = new Set<() => void>()

/**
 * Asks the page to show its focused item again. A link to the hash the person is already on
 * fires no hashchange, so a click on it calls this instead.
 */
export function refocus() {
  refocusCount++
  refocusSubs.forEach((fn) => fn())
}

/** How long a focused item stays marked. */
export const FOCUS_MS = 4000

/**
 * Scrolls the element for `id` to the middle of the view once per navigation, and returns the
 * id while it is marked (for FOCUS_MS) so the page can highlight it. `present` says the item
 * is on the page now, so a list that loads after the route changes still gets its focus; a
 * `refocus()` runs it again for the same id.
 */
export function useFocusTarget(id: number | undefined, present: boolean, selector: (id: number) => string): number | undefined {
  const pulse = useSyncExternalStore(
    (fn) => {
      refocusSubs.add(fn)
      return () => void refocusSubs.delete(fn)
    },
    () => refocusCount,
  )
  const [lit, setLit] = useState<number | undefined>()
  const done = useRef('')
  const timer = useRef<number | undefined>(undefined)
  useEffect(() => {
    if (!id) {
      done.current = ''
      return
    }
    const key = `${id}:${pulse}`
    if (!present || done.current === key) return
    const el = document.querySelector(selector(id))
    if (!el) return
    done.current = key
    el.scrollIntoView?.({ block: 'center' })
    window.clearTimeout(timer.current)
    // The pulse must show on the commit that found the element, so this is a deliberate one-shot set.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setLit(id)
    timer.current = window.setTimeout(() => setLit(undefined), FOCUS_MS)
  }, [id, present, pulse, selector])
  useEffect(() => () => window.clearTimeout(timer.current), [])
  return id && lit === id ? lit : undefined
}

/** The page the person was on before this one, and how far down it they had scrolled. */
export type Came = { hash: string; scroll: number }

let here = typeof window === 'undefined' ? '' : window.location.hash
let before: Came | undefined
const scrolls = new Map<string, number>()

if (typeof window !== 'undefined') {
  window.addEventListener('scroll', () => scrolls.set(here, window.scrollY), { passive: true })
  window.addEventListener('hashchange', () => {
    const now = window.location.hash
    if (now === here) return
    before = { hash: here, scroll: scrolls.get(here) ?? 0 }
    here = now
  })
}

/** The page this one was reached from within the app, or undefined when it was opened directly (or from nowhere a link can return to). */
export function cameFrom(): Came | undefined {
  if (!before || parse(before.hash).page === 'missing') return undefined
  return before
}
