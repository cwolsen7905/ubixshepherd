import { lazy, Suspense, useMemo, useRef, useState } from 'react'
import { boardItems, counts as boardCounts, dismissedCount } from './model/board'
import { useKeys } from './hooks'
import { go, href, useRoute } from './router'
import { useSnapshot } from './state/context'
import { BoardPage } from './pages/Board'
import { ChatPage } from './pages/Chat'
import { FilesPage } from './pages/Files'
import { HistoryPage } from './pages/History'
import { RulesPage } from './pages/Rules'
import { ClassifiersPage } from './pages/Classifiers'
import { GuardrailsPage } from './pages/Guardrails'
import { InboxPage } from './pages/Inbox'
import { NextPage } from './pages/Next'
import { LanePage } from './pages/Lane'
import { LogPage } from './pages/Log'
import { WorkerLanePage, WorkerLogPage } from './workers/panes'
import { WorkersPage } from './workers/WorkersPage'
import { WorkerPage } from './workers/WorkerPage'
import { GroupPage } from './pages/Group'
import { GroupsPage } from './pages/Groups'
import { StatusPage } from './pages/Status'
import { RunsPage } from './pages/Runs'
import { SettingsPage } from './pages/Settings'
import { TimelinePage } from './pages/Timeline'
import { UsagePage } from './pages/Usage'
import { DaemonStatus } from './components/DaemonStatus'
import { SignOut } from './auth/SignOut'
import { RailSpend } from './shell/RailSpend'
import { ErrorBoundary } from './components/ErrorBoundary'
import { LoadingRows } from './ui/LoadingRows'
import { Help } from './components/Help'
import { InspectorFrame } from './inspector/Inspector'
import { CommandPalette, type PaletteHandle } from './palette/CommandPalette'
import { statusCounts } from './state/attention'
import { ArtifactsPage } from './pages/Artifacts'
import { UpdateNotice } from './components/UpdateNotice'
import { Shell } from './shell/Shell'
import { OfflineBanner, OfflineProvider } from './shell/Offline'
import { ToastProvider } from './ui'
import { RestartLine, drainOf, restartWords } from './shell/Restart'
import { StatusCounts } from './shell/StatusCounts'
import { popLists } from './shell/statusItems'
import { useShellMode } from './shell/useMedia'
import { useMode } from './inspector/useMode'
import type { NavKey } from './shell/nav'
import { useChatLink } from './shell/chatLink'
import { useAttentionChrome } from './shell/useAttentionChrome'
import { readShowDismissed, writeShowDismissed } from './model/board'

// The file pages load on their own with their markdown and highlighting libraries.
const RepoFilesPage = lazy(() => import('./repofiles/RepoFilesPage'))

export function App() {
  const route = useRoute()
  const snap = useSnapshot()
  const [showDismissed, setShowDismissed] = useState(() => readShowDismissed(window.localStorage))
  const items = useMemo(() => boardItems({ ...snap, showDismissed }), [snap, showDismissed])
  const hidden = useMemo(() => dismissedCount(snap.lanes, snap.runs), [snap.lanes, snap.runs])
  const [help, setHelp] = useState(false)
  const pending = useRef('')
  const paletteRef = useRef<PaletteHandle>(null)
  const boardBroken = boardCounts(items).broken

  useAttentionChrome(snap.waiting)

  useKeys(
    {
      '?': () => setHelp((h) => !h),
      Escape: () => setHelp(false),
      g: () => {
        pending.current = 'g'
        window.setTimeout(() => (pending.current = ''), 1200)
      },
      b: () => pending.current === 'g' && go(href.board()),
      d: () => pending.current === 'g' && go(href.decisions()),
      t: () => pending.current === 'g' && go(href.timeline()),
      c: () => pending.current === 'g' && go(href.chat()),
      n: () => pending.current === 'g' && go(href.next()),
      a: () => pending.current === 'g' && go(href.artifacts()),
    },
    [],
  )

  const spend = snap.spend
  const chat = useChatLink()
  const input = { ...snap, showDismissed }
  const counts = statusCounts(input)
  const lists = useMemo(() => popLists({ ...snap, showDismissed }, snap.updated), [snap, showDismissed])
  const unseenNav = useMemo(() => new Set<NavKey>(boardCounts(items).done > 0 ? ['board'] : []), [items])
  const drain = drainOf(snap.status)
  const mode = useShellMode()
  const inspector = useMode()

  const footer = (
    <>
      {spend && (
        <ErrorBoundary region="The spend bar">
          <RailSpend spend={spend} />
        </ErrorBoundary>
      )}
      {drain && <RestartLine drain={drain} />}
      <div className="sh-foot-row">
        <ErrorBoundary region="The daemon status">
          <DaemonStatus
            error={snap.error}
            downSince={snap.downSince}
            ready={snap.ready}
            chat={chat}
            spend={spend}
            counts={counts}
            restart={drain ? restartWords(drain, snap.updated) : null}
            watch
          />
        </ErrorBoundary>
        <button type="button" className="sh-help-btn" onClick={() => setHelp(true)} aria-label="Keys and glyphs" title="Keys and glyphs (?)">
          ?
        </button>
      </div>
      {mode !== 'sheet' && <StatusCounts counts={counts} lists={lists} />}
      <ErrorBoundary region="The update notice">
        <UpdateNotice />
      </ErrorBoundary>
      <ErrorBoundary region="Sign out">
        <SignOut />
      </ErrorBoundary>
    </>
  )

  return (
    <OfflineProvider error={snap.error} downSince={snap.downSince}>
      <ToastProvider>
      <Shell
        route={route}
        waiting={snap.waiting}
        workspaces={snap.status?.workspaces ?? []}
        footer={footer}
        boardBroken={boardBroken}
        lanes={snap.lanes}
        unseen={unseenNav}
        status={{ counts, lists }}
        sideBeside={Boolean(route.open) && inspector === 'split'}
        paletteOpen={() => paletteRef.current?.open()}
        banner={<OfflineBanner error={snap.error} />}
      >
        <InspectorFrame open={route.open}>
        {route.page === 'board' && (
          <BoardPage
            items={items}
            range={route.range}
            dismissed={{
              count: hidden,
              show: showDismissed,
              onShow: (on) => {
                setShowDismissed(on)
                writeShowDismissed(window.localStorage, on)
              },
            }}
          />
        )}
        {route.page === 'groups' && <GroupsPage />}
        {route.page === 'group' && <GroupPage key={route.name} name={route.name} />}
        {route.page === 'unassigned' && <GroupPage key="unassigned" name={null} />}
        {route.page === 'runs' && <RunsPage range={route.range} agent={route.agent} lane={route.lane} />}
        {route.page === 'timeline' && <TimelinePage range={route.range} agent={route.agent} />}
        {route.page === 'usage' && <UsagePage range={route.range} from={route.from} to={route.to} />}
        {route.page === 'inbox' && <InboxPage kind={route.kind} />}
        {route.page === 'history' && <HistoryPage kind={route.kind} group={route.group} q={route.q} />}
        {route.page === 'files' && <FilesPage repo={route.repo} lane={route.lane} gitRef={route.ref} />}
        {route.page === 'next' && <NextPage />}
        {route.page === 'artifacts' && <ArtifactsPage repo={route.repo} lane={route.lane} run={route.run} topic={route.topic} />}
        {route.page === 'chat' && <ChatPage />}
        {route.page === 'status' && <StatusPage />}
        {/* Settings' Policy pages: Rules, Classifiers and Guardrails are pages of their own; Review bots and merging is a settings form. */}
        {route.page === 'settings' && route.section === 'rules' && <RulesPage />}
        {route.page === 'settings' && route.section === 'classifiers' && <ClassifiersPage />}
        {route.page === 'settings' && route.section === 'guardrails' && <GuardrailsPage />}
        {route.page === 'settings' && route.section !== 'rules' && route.section !== 'classifiers' && route.section !== 'guardrails' && (
          <SettingsPage section={route.section} scope={route.scope} />
        )}
        {route.page === 'lane' && <LanePage key={route.id} id={route.id} />}
        {route.page === 'log' && <LogPage key={route.run} run={route.run} />}
        {route.page === 'workers' && <WorkersPage />}
        {route.page === 'worker' && <WorkerPage key={route.name} name={route.name} />}
        {route.page === 'worker-lane' && <WorkerLanePage key={`${route.worker}#${route.id}`} worker={route.worker} id={route.id} />}
        {route.page === 'worker-log' && <WorkerLogPage key={`${route.worker}#${route.run}`} worker={route.worker} run={route.run} />}
        {route.page === 'repo-files' && (
          <Suspense fallback={<LoadingRows />}>
            <RepoFilesPage key={`${route.worker ?? ''}#${route.repo}#${route.workspace ?? ''}`} {...route} />
          </Suspense>
        )}
        {route.page === 'missing' && (
          <p className="empty">
            Nothing lives at <code>{route.path}</code>. <a href={href.board()}>Go to the board</a>.
          </p>
        )}
        </InspectorFrame>
      </Shell>
      {help && <Help onClose={() => setHelp(false)} />}
      <CommandPalette ref={paletteRef} />
      </ToastProvider>
    </OfflineProvider>
  )
}
