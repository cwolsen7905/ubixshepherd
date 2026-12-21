import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from 'react'
import { agentSignIns, ApiError, config as configApi, daemonInfo, history, tenantSettings as tenantApi } from '../api/client'
import type { AgentSignIn, SignInState, RunRecord, ConfigDoc, ConfigField, ConfigPreview, ConfigRefusal, ConfigRisk, StatusDetail, TenantSettingsDoc } from '../api/types'
import { clockTime, since, usd } from '../format'
import { mergeHistories, rangeStart } from '../model/history'
import { useNow } from '../hooks'
import {
  deletedGroups, dotted, fieldState, getAt, listText, mapText, moveRepo, NEW_GROUP, opsOf, ownerOf, parseList, parseMap, pickScope, GROUP_NAME,
  problemsFor, groupRepos, removeGroup, revert, scopes, setValue, show, unsetValue, type Draft, type Scope,
} from '../model/settings'
import { go, href, signInOpen, useRoute, withOpen, type SettingsSection } from '../router'
import { SETTINGS_LABELS } from '../shell/nav'
import { DeviceList } from '../auth/DeviceList'
import { WorkerList } from '../cluster/WorkerList'
import { ReviewBotsPage } from '../reviewbots'
import { ClassifiersPage } from './Classifiers'
import { GuardrailsPage } from './Guardrails'
import { RulesPage } from './Rules'
import { Button, Chip, ErrorState, LoadingRows } from '../ui'
import { Confirm } from '../ui/Confirm'
import { Kbd } from '../ui/Kbd'
import { StatusGlyph } from '../ui/StatusGlyph'
import { readTheme, setTheme, subscribeTheme, THEMES } from '../theme/theme'
export { THEME_KEY } from '../theme/theme'
import './Settings.css'

/** Which settings the form edits: the config file, or the tenant's own in the store. */
type Source = 'file' | 'tenant'
const SOURCES: [Source, string][] = [['file', 'Config file'], ['tenant', 'This tenant']]

/**
 * One read of a source: the document the form edits, and the tenant's settings. On the
 * config file the tenant's are read too, to mark the keys they override; a session that
 * cannot read them sees the file as before.
 */
async function readSource(src: Source): Promise<{ doc: ConfigDoc; tenant: TenantSettingsDoc | null }> {
  if (src === 'tenant') {
    const t = await tenantApi.get()
    return { doc: { ...t, path: t.file ? `the settings of tenant ${t.tenant}, over ${t.file}` : `the settings of tenant ${t.tenant}` }, tenant: t }
  }
  const [doc, tenant] = await Promise.all([configApi.get(), tenantApi.get().catch(() => null)])
  return { doc, tenant }
}

const RISK_HINT ='Raising this gives agents more power; saving asks you to confirm.'
const RESTART_HINT = 'Applies when the daemon next starts.'

const message = (e: unknown) => (e instanceof Error ? e.message : String(e))

/** A refusal's structured body, when the daemon sent one. */
function refusal(e: unknown): ConfigRefusal | null {
  if (e instanceof ApiError && e.body && typeof e.body === 'object') return e.body as ConfigRefusal
  return null
}

interface FieldProps {
  scope: Scope
  field: ConfigField
  draft: Draft
  onDraft: (d: Draft) => void
  problems: string[]
  /** For the tenant's settings: where each value set came from, so an unset field says it is the file's. */
  origins?: Record<string, string>
  /** For the config file: the value the tenant's settings set over this key, when they do; the file's is then not in force. */
  overridden?: { value: unknown }
}

const OVERRIDE_HINT = 'This tenant’s settings set this key, so the file’s value is not in force. Change it under Editing: This tenant.'

function FieldValue({ field, value, disabled, onChange, id }: { field: ConfigField; value: unknown; disabled: boolean; onChange: (v: unknown) => void; id: string }) {
  switch (field.kind) {
    case 'bool':
      return <input id={id} type="checkbox" checked={value !== false && value !== undefined && value !== null} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
    case 'enum':
      return (
        <select id={id} value={String(value ?? '')} disabled={disabled} onChange={(e) => onChange(e.target.value)}>
          {value === undefined || value === '' ? <option value="" /> : null}
          {(field.choices ?? []).map((c) => <option key={c} value={c}>{c}</option>)}
        </select>
      )
    case 'number':
      return (
        <input id={id} type="number" value={typeof value === 'number' ? value : String(value ?? '')} disabled={disabled}
          onChange={(e) => onChange(e.target.value === '' ? '' : Number(e.target.value))} />
      )
    case 'text':
      return <textarea id={id} rows={4} value={String(value ?? '')} disabled={disabled} onChange={(e) => onChange(e.target.value)} />
    case 'list':
      return <textarea id={id} rows={3} value={listText(value)} disabled={disabled} placeholder="one per line" onChange={(e) => onChange(parseList(e.target.value))} />
    case 'map':
      return <textarea id={id} rows={3} value={mapText(value)} disabled={disabled} placeholder="name: value, one per line" onChange={(e) => onChange(parseMap(e.target.value))} />
    case 'json':
      return <JsonBox id={id} value={value} disabled={disabled} onChange={onChange} />
    default:
      return <input id={id} type="text" value={String(value ?? '')} disabled={disabled} onChange={(e) => onChange(e.target.value)} />
  }
}

/** A structured value as JSON text; it is sent once it parses. */
function JsonBox({ id, value, disabled, onChange }: { id: string; value: unknown; disabled: boolean; onChange: (v: unknown) => void }) {
  const [text, setText] = useState(() => JSON.stringify(value ?? null, null, 2))
  const [bad, setBad] = useState(false)
  return (
    <>
      <textarea id={id} rows={6} className="mono" value={text} disabled={disabled} aria-invalid={bad}
        onChange={(e) => {
          setText(e.target.value)
          try {
            onChange(JSON.parse(e.target.value))
            setBad(false)
          } catch {
            setBad(true)
          }
        }} />
      {bad && <span className="field-problem">Not valid JSON yet; the last valid value is kept.</span>}
    </>
  )
}

function Field({ scope, field, draft, onDraft, problems, origins, overridden }: FieldProps) {
  const path = [...scope.root, ...field.key]
  const full = dotted(path)
  const st = fieldState(scope, field, draft)
  const id = `f-${full}`
  const inherited = scope.inherits
  const mine = problemsFor(problems, full)
  return (
    <div className={`field${st.set ? ' is-set' : ''}${st.dirty ? ' is-dirty' : ''}${field.kind === 'list' || field.kind === 'map' || field.kind === 'json' ? ' field-wide' : ''}`}>
      <div className="field-head">
        <label htmlFor={id}>{field.label}</label>
        {field.risk && (
          <span className="tag-risk" title={RISK_HINT}>
            <Chip>Power</Chip><span className="visually-hidden"> {RISK_HINT}</span>
          </span>
        )}
        {field.restart && (
          <span title={RESTART_HINT}>
            <Chip>Restart</Chip><span className="visually-hidden"> {RESTART_HINT}</span>
          </span>
        )}
        {overridden && (
          <span title={OVERRIDE_HINT}>
            <Chip>Tenant overrides</Chip><span className="visually-hidden"> {OVERRIDE_HINT}</span>
          </span>
        )}
        <label className="override">
          <input type="checkbox" checked={st.set} 
            aria-label={`${inherited ? 'Override' : 'Set'} ${field.label}`}
            onChange={(e) => {
              if (!e.target.checked) {
                onDraft(unsetValue(draft, path))
                return
              }
              // Start from what is in force, so turning it on changes nothing until edited.
              const v = st.value ?? (field.kind === 'list' ? [] : field.kind === 'map' || field.kind === 'json' ? {} : field.kind === 'bool' ? false : '')
              onDraft(setValue(draft, path, v))
            }} />
          <span>{inherited ? 'Override' : 'Set'}</span>
        </label>
        {st.dirty && (
          <Button variant="ghost" size="small" onClick={() => onDraft(revert(draft, path))}>Undo</Button>
        )}
      </div>
      <div className="field-body">
        <FieldValue key={`${full}:${st.set}`} id={id} field={field} value={st.value} disabled={!st.set}
          onChange={(v) => onDraft(setValue(draft, path, v))} />
        {!st.set && (
          <span className="faint field-hint">
            {origins?.[full] === 'file' ? 'from the file' : inherited ? 'inherited' : 'default'}: {show(st.value)}
          </span>
        )}
        {overridden && <span className="faint field-hint">in force from this tenant’s settings: {show(overridden.value)}</span>}
      </div>
      {field.help && <p className="field-help">{field.help}</p>}
      {mine.map((p) => <p key={p} className="field-problem" role="alert">{p}</p>)}
    </div>
  )
}

/**
 * A group's repos as checkboxes over every configured repo. A repo already in another
 * group says which; ticking it moves it, and the move is part of the same review.
 */
function RepoPicker({ group, doc, draft, added, repos, onDraft }: {
  group: string
  doc: ConfigDoc
  draft: Draft
  added: string[]
  repos: string[]
  onDraft: (d: Draft) => void
}) {
  const map = groupRepos(doc, draft, added)
  const mine = new Set(map.get(group) ?? [])
  const names = [...new Set([...repos, ...mine])].sort()
  const saved = new Set(asList(doc.groups[group]?.raw.repos))
  return (
    <fieldset className="field field-wide repo-picker">
      <legend>Repos</legend>
      {names.length === 0 && <p className="faint">No repo is configured yet. Add one first.</p>}
      <ul>
        {names.map((r) => {
          const owner = ownerOf(map, r)
          const elsewhere = owner !== undefined && owner !== group
          return (
            <li key={r}>
              <label>
                <input
                  type="checkbox"
                  checked={mine.has(r)}
                  onChange={(e) => onDraft(moveRepo(doc, draft, added, group, r, e.target.checked))}
                />{' '}
                <code>{r}</code>
              </label>{' '}
              <span className={elsewhere ? 'tone-warn' : 'faint'}>
                {mine.has(r) ? (saved.has(r) ? 'in this group' : 'added here') : elsewhere ? `in ${owner}: ticking moves it here` : 'in no group'}
              </span>
            </li>
          )
        })}
      </ul>
      <p className="field-help">A repo is in at most one group. Moving one changes both groups in the same saved change.</p>
    </fieldset>
  )
}

const asList = (v: unknown): string[] => (Array.isArray(v) ? v.map(String) : [])

/** Delete a group, after saying what happens to its repos. */
function DeleteGroup({ name, repos, onDelete }: { name: string; repos: string[]; onDelete: () => void }) {
  const [asking, setAsking] = useState(false)
  if (!asking) {
    return <Button variant="danger" onClick={() => setAsking(true)}>Delete group…</Button>
  }
  return (
    <div className="banner tone-warn" role="group" aria-label={`Delete group ${name}`}>
      <p>
        Delete group <strong>{name}</strong>?{' '}
        {repos.length > 0 ? <>Its repos ({repos.join(', ')}) become Ungrouped.</> : 'It has no repos.'} Its budget, caches
        and intake rules go with it, and a rule in another group that names it will stop the save until it is changed.
        Nothing is written until you review and save.
      </p>
      <Button variant="danger" onClick={onDelete}>Delete {name}</Button>{' '}
      <Button onClick={() => setAsking(false)}>Cancel</Button>
    </div>
  )
}

// ---- The view: sections of staged rows, then the diff bar. ----

const AGENTS = ['claude', 'copilot', 'cursor', 'opencode']

const KEYS: [string, string[]][] = [
  ['Search or act', ['⌘', 'K']], ['Next waiting item', [']']], ['Move down', ['j']], ['Move up', ['k']],
  ['Open', ['Enter']], ['Pick option', ['1–9']], ['Send, then next', ['⌘', 'Enter']], ['Close', ['Esc']], ['Keys', ['?']],
]

/** The model as the sub-line shows it: no provider prefix. */
const bareModel = (m: string) => m.slice(m.indexOf('/') + 1)

/** An agent's sub-line: today's lanes and spend, or when its quota hold lifts. */
function AgentLine({ agent, model, today, hold, now }: { agent: string; model: string; today?: AgentToday | null; hold?: { until: string }; now: number }) {
  if (hold) return <div className="sh-setting-desc" data-agent={agent}><StatusGlyph glyph="‖" tone="idle" label="Held" /> Out of quota until {clockTime(hold.until, now)}</div>
  if (today === null) return null
  if (!today && !model) return <div className="sh-setting-desc" data-agent={agent}>Uses its CLI’s own default model</div>
  const { lanes, usd: spent, more } = today ?? { lanes: 0, usd: 0, more: false }
  return <div className="sh-setting-desc" data-agent={agent}>{lanes}{more ? '+' : ''} {lanes === 1 && !more ? 'lane' : 'lanes'} · {usd(spent) || '$0.00'} today</div>
}

/** What the daemon keeps for one agent's sign-in, in a few words: the person's own first, then the tenant's. */
export function signInWords(a: AgentSignIn, now: number): string {
  const one = (s: SignInState) => `${a.kinds[s.kind] ?? s.kind}, set ${since(s.set, now) || 'just now'} ago`
  if (a.user) return `Signed in for you: ${one(a.user)}`
  if (a.tenant) return `Signed in for the tenant: ${one(a.tenant)}`
  return `Not signed in by Shepherd on ${a.machine}; the CLI’s own login is used, if any`
}

/** Each agent Shepherd can sign in on the daemon's machine, with Sign in opening its panel. */
function SignInRows({ now }: { now: number }) {
  const [agents, setAgents] = useState<AgentSignIn[] | null>(null)
  const [problem, setProblem] = useState('')
  const route = useRoute()
  // Read again as the panel opens and closes, so a sign-in made there shows here.
  const panel = route.open?.kind === 'signin'
  useEffect(() => {
    let live = true
    agentSignIns.list().then(
      (l) => { if (live) { setAgents(l); setProblem('') } },
      // A daemon from before sign-ins answers 404: it has none to show.
      (e: unknown) => { if (live) setProblem(e instanceof ApiError && e.status === 404 ? '' : message(e)) },
    )
    return () => { live = false }
  }, [panel])
  if (problem) {
    return (
      <SettingRow name="signin" label="Agent sign-ins" desc={<><StatusGlyph glyph="✗" tone="bad" label="Broken" /> Could not read them: {problem}</>}>
        <span />
      </SettingRow>
    )
  }
  if (!agents) return null
  return (
    <>
      {agents.map((a) => (
        <SettingRow key={a.agent} name={`signin-${a.agent}`} label={<>Sign-in for <b>{a.agent}</b></>} desc={
          <><StatusGlyph glyph={a.user || a.tenant ? '✓' : '○'} tone={a.user || a.tenant ? 'ok' : 'idle'} label={a.user || a.tenant ? 'Signed in' : 'Not signed in'} /> {signInWords(a, now)}</>
        }>
          <a className="sh-btn" href={withOpen(window.location.hash, signInOpen(a.agent))} aria-label={`Sign ${a.label} in`}>{a.user || a.tenant ? 'Change' : 'Sign in'}</a>
        </SettingRow>
      ))}
    </>
  )
}

function SettingRow({ label, desc, was, children, name }: { label: ReactNode; desc?: ReactNode; was?: string; children: ReactNode; name?: string }) {
  return (
    <div className={`sh-setting${was !== undefined ? ' is-edited' : ''}`} data-component="SettingRow" data-setting={name}>
      <div>
        <div className="sh-setting-label">{label}</div>
        {desc && <div className="sh-setting-desc">{desc}</div>}
        {was !== undefined && <div className="sh-setting-was">Not saved · was {was}</div>}
      </div>
      {children}
    </div>
  )
}

function Stepper({ label, value, step, min, format, onChange }: { label: string; value: number; step: number; min: number; format: (n: number) => string; onChange: (n: number) => void }) {
  const round = (n: number) => Math.round(n * 100) / 100
  return (
    <span className="sh-stepper" data-component="Stepper">
      <button type="button" aria-label={`Less ${label}`} disabled={value <= min} onClick={() => onChange(Math.max(min, round(value - step)))}>−</button>
      <span className="sh-stepper-value">{format(value)}</span>
      <button type="button" aria-label={`More ${label}`} onClick={() => onChange(round(value + step))}>+</button>
    </span>
  )
}

function Segmented<T extends string>({ label, value, options, onPick }: { label: string; value: T; options: [T, string][]; onPick: (v: T) => void }) {
  return (
    <span className="sh-segmented" role="group" aria-label={label} data-component="Segmented">
      {options.map(([v, text]) => (
        <button key={v} type="button" aria-pressed={v === value} onClick={() => onPick(v)}>{text}</button>
      ))}
    </span>
  )
}

/** A dropdown button: the current choice with a caret, and the others in a menu under it. */
function Menu<T extends string>({ label, value, options, onPick }: { label: string; value: T; options: [T, string][]; onPick: (v: T) => void }) {
  const [open, setOpen] = useState(false)
  const root = useRef<HTMLSpanElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!open) return
    root.current?.querySelector<HTMLButtonElement>('[aria-checked="true"]')?.focus()
    const away = (e: MouseEvent) => {
      if (root.current && !root.current.contains(e.target as Node)) setOpen(false)
    }
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false)
        trigger.current?.focus()
        return
      }
      const items = [...(root.current?.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]') ?? [])]
      const at = items.indexOf(document.activeElement as HTMLButtonElement)
      const to = e.key === 'ArrowDown' ? (at + 1) % items.length : e.key === 'ArrowUp' ? (at - 1 + items.length) % items.length : e.key === 'Home' ? 0 : e.key === 'End' ? items.length - 1 : -1
      if (to < 0 || items.length === 0) return
      e.preventDefault()
      items[to]?.focus()
    }
    document.addEventListener('mousedown', away)
    document.addEventListener('keydown', key)
    return () => {
      document.removeEventListener('mousedown', away)
      document.removeEventListener('keydown', key)
    }
  }, [open])
  const current = options.find(([v]) => v === value)?.[1] ?? value
  return (
    <span ref={root} className="sh-menu" data-component="MenuButton" onBlur={(e) => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOpen(false) }}>
      <button ref={trigger} type="button" className="sh-btn" aria-haspopup="menu" aria-expanded={open} aria-label={`${label}: ${current}`} onClick={() => setOpen((o) => !o)}>
        {current} <span aria-hidden="true">▾</span>
      </button>
      {open && (
        <span className="sh-menu-list" role="menu" aria-label={label}>
          {options.map(([v, text]) => (
            <button key={v} type="button" role="menuitemradio" aria-checked={v === value} onClick={() => { setOpen(false); trigger.current?.focus(); if (v !== value) onPick(v) }}>{text}</button>
          ))}
        </span>
      )}
    </span>
  )
}

/** How often the page reads today's agent figures and quota holds again. */
const AGENT_REFRESH_MS = 30_000

/** What each agent did today: what it spent (the daemon's total over all its runs) and the lanes it ran in (`more` when the list of runs was cut). */
interface AgentToday { lanes: number; usd: number; more: boolean }

function useAgentToday(workspaces: number[], agents: string[]) {
  // null until a read has answered, and again after one fails: the page then says nothing of usage.
  const [rows, setRows] = useState<Map<string, AgentToday> | null>(null)
  const key = workspaces.join(',')
  const names = agents.join(',')
  useEffect(() => {
    if (!key) return
    let live = true
    const load = () => {
      const since = rangeStart('today', Date.now()).toISOString()
      // One read per agent: the totals are the daemon's, so a long day is not cut at the list's limit.
      void Promise.all(
        names.split(',').map((a) =>
          Promise.all(key.split(',').map((id) => history.runs(Number(id), since, a, 0))).then((parts) => {
            const h = mergeHistories(parts)
            const lanes = new Set((h.runs as RunRecord[]).flatMap((r) => (r.lane_id ? [r.lane_id] : [])))
            return [a, h.count === 0 ? null : { lanes: lanes.size, usd: h.cost_usd, more: h.count > h.runs.length }] as const
          }),
        ),
      ).then(
        (all) => {
          if (!live) return
          setRows(new Map(all.flatMap(([a, v]) => (v ? [[a, v] as const] : []))))
        },
        () => live && setRows(null),
      )
    }
    load()
    const t = window.setInterval(load, AGENT_REFRESH_MS)
    return () => {
      live = false
      window.clearInterval(t)
    }
  }, [key, names])
  return rows
}

/**
 * The diff's lines, each with the risk it carries. The YAML key path of every shown line is
 * tracked from its indentation, and an added line is risky only when that path is the risk's
 * full dotted path. A risk no shown line matches (a hunk without its parents) comes back
 * as `unplaced`, so it is still listed rather than pinned on a guess.
 */
function diffLines(diff: string, risky: ConfigRisk[]) {
  const claimed = new Set<number>()
  const stack: { indent: number; key: string }[] = []
  const lines = diff.split('\n').filter((l, i, all) => l !== '' || i < all.length - 1).map((text, i) => {
    const sign = text.startsWith('+') ? '+' : text.startsWith('-') ? '-' : text.startsWith('@@') ? '@' : ' '
    let risk: ConfigRisk | undefined
    if (sign === '@') stack.length = 0
    else if (sign !== '-') {
      const m = /^(\s*)(?:- )?([^\s:#][^:]*):(\s|$)/.exec(text.slice(1))
      if (m) {
        const indent = (m[1] ?? '').length
        while (stack.length > 0 && (stack[stack.length - 1]?.indent ?? 0) >= indent) stack.pop()
        const key = (m[2] ?? '').trim()
        const path = [...stack.map((x) => x.key), key].join('.')
        if (sign === '+') {
          const j = risky.findIndex((r, n) => !claimed.has(n) && r.path === path)
          if (j >= 0) {
            claimed.add(j)
            risk = risky[j]
          }
        }
        stack.push({ indent, key })
      }
    }
    return { i, sign, text: sign === '@' ? text : sign === ' ' ? text : text.slice(1), risk }
  })
  return { lines, unplaced: risky.filter((_, n) => !claimed.has(n)) }
}

function StagedBar({ preview, risky, problems, count, canWrite, why, busy, file = 'config.yaml', onDiscard, onSave }: {
  preview: ConfigPreview | null; risky: ConfigRisk[]; problems: string[]; count: number; canWrite: boolean; why?: string; busy: boolean; file?: string
  onDiscard: () => void; onSave: () => void
}) {
  const { lines, unplaced } = preview ? diffLines(preview.diff, risky) : { lines: [], unplaced: [] }
  return (
    <section className="sh-staged" aria-label="Unsaved changes" data-component="StagedBar">
      <div className="sh-staged-inner">
        <div className="sh-staged-head">
          <strong>{count} unsaved change{count === 1 ? '' : 's'}</strong>
          {risky.length > 0 && <span className="sh-risk-tag"><span aria-hidden="true">◆</span> {risky.length} risky</span>}
          <span className="sh-setting-desc">Nothing changes until you save.</span>
          <span className="sh-staged-actions">
            <Button variant="ghost" onClick={onDiscard}>Discard</Button>
            {canWrite && (
              <Button variant="attention" onClick={onSave} disabled={busy || !preview || !preview.diff || problems.length > 0}>
                {busy ? 'Saving…' : risky.length > 0 ? 'Save…' : 'Save'}
              </Button>
            )}
          </span>
        </div>
        {!canWrite && <p className="sh-setting-desc">{why ?? 'This session cannot save settings.'} The diff is what a save would write.</p>}
        {problems.length > 0 && (
          <div className="sh-staged-problems" role="alert">
            <strong>Not saved: the result is not a valid config.</strong>
            <ul>{problems.map((p) => <li key={p}>{p}</li>)}</ul>
          </div>
        )}
        <div className="sh-diff" role="region" aria-label={`Diff of ${file}`}>
          <div className="sh-diff-file">{file}</div>
          {!preview && problems.length === 0 && <div className="sh-diff-line"><span /><span className="sh-setting-desc">Working out the diff…</span></div>}
          {preview && !preview.diff && problems.length === 0 && <div className="sh-diff-line"><span /><span className="sh-setting-desc">These changes leave the file as it is.</span></div>}
          {lines.map((l) => (
            <div key={l.i}>
              <div className={`sh-diff-line${l.sign === '+' ? ' is-add' : l.sign === '-' ? ' is-del' : ''}`}>
                <span>{l.sign === '@' ? '' : l.sign === ' ' ? '' : l.sign}</span>
                <span className={l.sign === '@' ? 'sh-diff-gap' : undefined}>{l.text}</span>
                {l.risk && <span className="sh-risk-flag"><span aria-hidden="true">◆</span> Risky</span>}
              </div>
              {l.risk && <div className="sh-diff-why">{l.risk.why}.</div>}
            </div>
          ))}
        </div>
        {unplaced.length > 0 && (
          <ul className="sh-diff-unplaced" aria-label="Risky changes not shown on a line">
            {unplaced.map((r) => (
              <li key={r.path}><span className="sh-risk-flag"><span aria-hidden="true">◆</span> Risky</span> <code>{r.path}</code>: {r.why}.</li>
            ))}
          </ul>
        )}
      </div>
    </section>
  )
}

/** What each sub-page is for, under its heading. */
const SECTION_DESC: Record<SettingsSection, string> = {
  general: 'Budget, limits, Keep going, the forge watcher, and how this browser looks.',
  tenant: 'Whether these pages edit the config file or this tenant’s own settings.',
  groups: 'Each group’s repos, budget, caches and intake rules. The Groups view shows their work.',
  repos: 'Each repo’s profile: what it sets itself, and what it inherits from the defaults.',
  agents: 'Each agent CLI: its sign-in, its model and the permission mode its runs get.',
  workers: 'Enrol a machine as a worker, revoke its credential or remove it.',
  users: 'Who may sign in, and the devices signed in.',
  rules: 'What each layer lets an agent do: push, merge, tag and deploy.',
  classifiers: 'Classifiers are not built yet.',
  guardrails: 'Guardrails are not built yet.',
  merging: 'Who merges each repo, the review bots, and the rules over them.',
}

/**
 * The Policy sub-pages that are pages of their own rather than part of the form. They are shown
 * by SettingsPage, so the draft staged on the other sub-pages stays while one is open, its bar
 * at the foot.
 */
const OWN_PAGES: Partial<Record<SettingsSection, () => ReactNode>> = {
  rules: () => <RulesPage />,
  classifiers: () => <ClassifiersPage />,
  guardrails: () => <GuardrailsPage />,
}

/** The scopes each sub-page's field editor offers. */
const EDITOR_SCOPES: Partial<Record<SettingsSection, (s: Scope) => boolean>> = {
  general: (s) => s.id === 'daemon' || s.id === 'chat',
  repos: (s) => s.id === 'defaults' || s.id.startsWith('repo:'),
  groups: (s) => s.id.startsWith('group:'),
  agents: (s) => s.id === 'defaults' || s.id === 'desk' || s.id === 'opencode',
}

/**
 * On Agents, the defaults show only their agent keys (model, permission mode): the rest of
 * the defaults are a repo profile's, on Repos.
 */
function agentScope(s: Scope): Scope {
  if (s.id !== 'defaults') return s
  return { ...s, label: 'Agent defaults', section: { ...s.section, label: 'Agent defaults', fields: s.section.fields.filter((f) => f.key[0] === 'agent') } }
}

export function SettingsPage({ section = 'general', scope: scopeId }: { section?: SettingsSection; scope?: string }) {
  const [doc, setDoc] = useState<ConfigDoc | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [draft, setDraft] = useState<Draft>({})
  const [preview, setPreview] = useState<ConfigPreview | null>(null)
  const [problems, setProblems] = useState<string[]>([])
  const [risky, setRisky] = useState<ConfigRisk[]>([])
  const [asking, setAsking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState<{ tone: 'ok' | 'bad'; text: string } | null>(null)
  const [stale, setStale] = useState(false)
  const [added, setAdded] = useState<string[]>([])
  const [newRepo, setNewRepo] = useState('')
  const [addedGroups, setAddedGroups] = useState<string[]>([])
  const [newGroup, setNewGroup] = useState('')
  const [groupProblem, setGroupProblem] = useState<string | null>(null)
  const theme = useSyncExternalStore(subscribeTheme, readTheme)
  const [forge, setForge] = useState<StatusDetail['forge'] | 'unknown' | undefined>(undefined)
  const [workspaces, setWorkspaces] = useState<{ id: number; name: string }[]>([])
  const [holds, setHolds] = useState<{ agent: string; until: string }[]>([])
  const groupBox = useRef<HTMLInputElement>(null)
  const now = useNow()
  const today = useAgentToday(section === 'agents' ? workspaces.map((w) => w.id) : [], AGENTS)

  // Which settings the form edits: the daemon's config file, or the tenant's own in the
  // store, which lie over the file per key. Both stage, diff and confirm the same way.
  const [source, setSource] = useState<Source>('file')
  const [tenantDoc, setTenantDoc] = useState<TenantSettingsDoc | null>(null)
  const editor = source === 'tenant' ? tenantApi : configApi

  // Each read is numbered: only the latest one's answer is taken, so a slow answer for the
  // source the person just left never lands under the one they switched to.
  const loadSeq = useRef(0)
  const load = useCallback(() => {
    const seq = ++loadSeq.current
    readSource(source).then(
      (r) => {
        if (seq !== loadSeq.current) return
        setDoc(r.doc)
        setTenantDoc(r.tenant)
        setLoadError(null)
        setStale(false)
      },
      (e: unknown) => {
        if (seq === loadSeq.current) setLoadError(message(e))
      },
    )
  }, [source])
  // Switching reads the other source first and changes over only once it has it: a read
  // that fails leaves the page on the source it was on, with a notice, never stuck.
  const switchTo = (next: Source) => {
    const seq = ++loadSeq.current
    readSource(next).then(
      (r) => {
        if (seq !== loadSeq.current) return
        setSource(next)
        setDoc(r.doc)
        setTenantDoc(r.tenant)
        setLoadError(null)
        setStale(false)
      },
      (e: unknown) => {
        if (seq === loadSeq.current) setNotice({ tone: 'bad', text: `Could not read ${next === 'tenant' ? 'this tenant’s settings' : 'the config file'}: ${message(e)}` })
      },
    )
  }
  useEffect(() => load(), [load])
  useEffect(() => {
    const read = () =>
      daemonInfo.status().then(
        (s) => {
          setForge(s.detail?.forge ?? 'unknown')
          setWorkspaces((w) => (JSON.stringify(w) === JSON.stringify(s.workspaces ?? []) ? w : (s.workspaces ?? [])))
          setHolds(s.detail?.quota_holds ?? [])
        },
        () => setForge((f) => f ?? 'unknown'),
      )
    void read()
    const t = window.setInterval(() => void read(), AGENT_REFRESH_MS)
    return () => window.clearInterval(t)
  }, [])
  // "New group" on the Groups page lands here with the add box ready.
  const loaded = doc !== null
  useEffect(() => {
    if (scopeId === NEW_GROUP && loaded) groupBox.current?.focus()
  }, [scopeId, loaded])

  const ops = useMemo(() => opsOf(draft), [draft])
  // The diff follows the staged edits. A preview writes nothing.
  useEffect(() => {
    if (!doc || ops.length === 0) return
    let live = true
    const t = setTimeout(() => {
      editor.preview({ etag: doc.etag, ops }).then(
        (p) => {
          if (!live) return
          setPreview(p)
          setRisky(p.risky ?? [])
          setProblems([])
        },
        (e: unknown) => {
          if (!live) return
          const r = refusal(e)
          if (e instanceof ApiError && e.status === 409) setStale(true)
          else if (e instanceof ApiError && e.status === 422 && r?.problems) {
            setProblems(r.problems)
            setPreview({ etag: doc.etag, diff: '' })
            setRisky([])
          } else setNotice({ tone: 'bad', text: message(e) })
        },
      )
    }, 200)
    return () => {
      live = false
      clearTimeout(t)
    }
  }, [doc, ops, editor])

  const gone = useMemo(() => deletedGroups(draft), [draft])
  const all = useMemo(
    () => (doc ? scopes(doc, added, addedGroups).filter((s) => !(s.id.startsWith('group:') && gone.has(s.id.slice('group:'.length)))) : []),
    [doc, added, addedGroups, gone],
  )

  const own = OWN_PAGES[section]
  // Nothing can be staged before the config is read, so a page of its own needs no form yet.
  // The same shape as with the form below, so the page is not mounted again once the config is read.
  if (own && !doc) return <>{own()}{null}</>
  if (loadError && !doc) return <div className="sh-settings"><ErrorState what="Settings" error={loadError} /></div>
  if (!doc) return <div className="sh-settings"><LoadingRows /></div>

  const readOnly = !doc.can_write
  const pick = EDITOR_SCOPES[section]
  const mine = pick ? all.filter(pick).map((s) => (section === 'agents' ? agentScope(s) : s)) : []
  const scope = pickScope(mine, scopeId)

  const onDraft = (d: Draft) => {
    setDraft(d)
    setPreview(null)
    setProblems([])
    setRisky([])
    setNotice(null)
  }

  // What is saved for a path, and what it reads as with the staged edits.
  // On the config file, the value the tenant's settings put in force over a key they set
  // (the key itself, or any key under it), so the field can say the file's is not in force.
  const overriddenAt = (path: string[]): { overridden?: { value: unknown } } => {
    if (source !== 'file' || !tenantDoc) return {}
    const full = dotted(path)
    const set = Object.entries(tenantDoc.origins).some(([p, from]) => from === 'tenant' && (p === full || p.startsWith(`${full}.`)))
    if (!set) return {}
    const value = path[0] === 'repos' && path.length > 2 ? getAt(tenantDoc.repos[path[1] ?? '']?.effective, path.slice(2)) : getAt(tenantDoc.effective, path)
    return { overridden: { value } }
  }
  const saved = (path: string[]): unknown => (path[0] === 'repos' && path.length > 2 ? getAt(doc.repos[path[1] ?? '']?.effective, path.slice(2)) : getAt(doc.effective, path))
  const staged = (path: string[]): unknown => {
    const op = ops.find((o) => dotted(o.path) === dotted(path))
    return op ? (op.unset ? saved(path) : op.value) : saved(path)
  }
  const stage = (path: string[], value: unknown) => onDraft(value === saved(path) ? revert(draft, path) : setValue(draft, path, value))
  const was = (path: string[], fmt: (v: unknown) => string = String): string | undefined => {
    const op = ops.find((o) => dotted(o.path) === dotted(path))
    return op ? fmt(saved(path)) : undefined
  }

  const attempt = async (confirm: string[]) => {
    setBusy(true)
    try {
      const change = { etag: doc.etag, ops, confirm }
      let done: { tone: 'ok' | 'bad'; text: string }
      if (source === 'tenant') {
        const out = await tenantApi.save(change)
        done = out.apply_error
          ? { tone: 'bad', text: `Saved for tenant ${tenantDoc?.tenant ?? ''}, but the daemon did not apply it: ${out.apply_error}` }
          : { tone: 'ok', text: out.applied ? 'Saved and applied. Running agents keep what they started with.' : `Saved for tenant ${tenantDoc?.tenant ?? ''}. Its work runs on it from now.` }
      } else {
        const out = await configApi.save(change)
        done = out.reloaded ? { tone: 'ok', text: 'Saved and reloaded. Running agents keep what they started with.' } : { tone: 'bad', text: `Saved, but the daemon did not reload it: ${out.reload_error ?? 'unknown error'}` }
      }
      setDraft({})
      setPreview(null)
      setRisky([])
      setAdded([])
      setAddedGroups([])
      setAsking(false)
      setNotice(done)
      load()
    } catch (e) {
      setAsking(false)
      const r = refusal(e)
      if (e instanceof ApiError && e.status === 409) {
        setStale(true)
        setPreview(null)
      } else if (e instanceof ApiError && e.status === 422 && r?.problems) setProblems(r.problems)
      else if (e instanceof ApiError && e.status === 428 && r?.risky) setRisky(r.risky)
      else setNotice({ tone: 'bad', text: message(e) })
    } finally {
      setBusy(false)
    }
  }
  const save = () => (risky.length > 0 ? setAsking(true) : attempt([]))

  const money = (n: number) => usd(n) || '$0.00'
  const num = (v: unknown) => (typeof v === 'number' ? v : 0)
  const budgetPath = ['daemon', 'budget']
  const capPath = ['keep_going', 'cap']
  const runsPath = ['daemon', 'max_runs']
  const polled = forge && forge !== 'unknown' && forge.last_poll ? since(forge.last_poll, now) : ''
  const pollEvery = String(getAt(doc.effective, ['daemon', 'poll']) ?? '')
  const models = (getAt(doc.defaults.effective, ['agent', 'model']) ?? {}) as Record<string, unknown>
  const groupOf = new Map<string, string>()
  for (const [p, v] of Object.entries(doc.groups)) for (const r of asList(v.effective.repos)) groupOf.set(r, p)

  // The config reads an old role: hub as controller; both still show the list.
  const role = (doc.effective.cluster as { role?: string } | undefined)?.role
  const controllerOn = role === 'controller' || role === 'hub'
  const hostedOn = typeof (doc.effective.daemon as { public?: unknown } | undefined)?.public === 'object'
  // What a worker joins: the controller's public address, not the one this browser may have reached it by.
  const publicURL = (doc.effective.daemon as { public?: { url?: unknown } } | undefined)?.public?.url

  /** The field editor over this sub-page's scopes: their list beside the chosen one's fields. */
  const fieldEditor = (add?: 'repo' | 'group', own = true) => {
    if (!scope && !add) return null
    const isGroup = scope?.id.startsWith('group:') ?? false
    const groupName = isGroup && scope ? scope.id.slice('group:'.length) : ''
    const fieldGroups = new Map<string, ConfigField[]>()
    for (const f of scope?.section.fields ?? []) {
      const g = f.group ?? ''
      fieldGroups.set(g, [...(fieldGroups.get(g) ?? []), f])
    }
    const link = (s: Scope) => href.settingsPage(section, s.id)
    const overrides = (s: Scope) => (s.id.startsWith('repo:') ? (doc.repos[s.label]?.overridden.length ?? 0) : -1)
    const list = (heading: string, items: Scope[]) =>
      items.length === 0 ? null : (
        <>
          {heading && <h3>{heading}</h3>}
          <ul>
            {items.map((s) => {
              const n = overrides(s)
              return (
                <li key={s.id}>
                  <a href={link(s)} aria-current={s.id === scope?.id ? 'page' : undefined}>
                    <span>{s.label}</span>
                    {n > 0 && <span className="faint" title={`${n} ${n === 1 ? 'key' : 'keys'} set over the defaults`}>{n} set</span>}
                  </a>
                </li>
              )
            })}
          </ul>
        </>
      )
    const layout = (
      <div className="sh-advanced-layout" data-component="FieldEditor">
        <nav className="settings-nav" aria-label={`${SETTINGS_LABELS[section]} settings`}>
          {list('', mine.filter((s) => !s.id.includes(':')))}
          {list(mine.some((s) => !s.id.includes(':')) ? (add === 'group' ? 'Groups' : 'Repos') : '', mine.filter((s) => s.id.includes(':')))}
          {add === 'repo' && !readOnly && (
            <form className="add-repo" onSubmit={(e) => {
              e.preventDefault()
              const n = newRepo.trim()
              if (!n) return
              setAdded((a) => (a.includes(n) ? a : [...a, n]))
              setNewRepo('')
              go(href.settingsPage('repos', `repo:${n}`))
            }}>
              <label className="visually-hidden" htmlFor="new-repo">Repo name</label>
              <input id="new-repo" value={newRepo} placeholder="add a repo" onChange={(e) => setNewRepo(e.target.value)} />
              <Button type="submit" size="small">Add</Button>
            </form>
          )}
          {add === 'group' && !readOnly && (
            <form className="add-repo" onSubmit={(e) => {
              e.preventDefault()
              const n = newGroup.trim()
              if (!n) return
              if (!GROUP_NAME.test(n)) {
                setGroupProblem('A group name uses letters, digits, dots, dashes and underscores.')
                return
              }
              setGroupProblem(null)
              setNewGroup('')
              if (!(n in doc.groups) && !addedGroups.includes(n)) {
                setAddedGroups((a) => [...a, n])
                // An entry with its list of repos, so the group is written even if empty.
                onDraft(setValue(draft, ['groups', n, 'repos'], []))
              }
              go(href.settingsPage('groups', `group:${n}`))
            }}>
              <label className="visually-hidden" htmlFor="new-group">Group name</label>
              <input id="new-group" ref={groupBox} value={newGroup} placeholder="add a group" aria-invalid={groupProblem !== null}
                onChange={(e) => setNewGroup(e.target.value)} />
              <Button type="submit" size="small">Add</Button>
            </form>
          )}
          {add === 'group' && groupProblem && <p className="field-problem" role="alert">{groupProblem}</p>}
        </nav>
        <div className="settings-main">
          {!scope && <p className="sh-setting-desc">{add === 'group' ? 'No group yet. Add one to give it repos and a budget.' : 'No repo is configured yet. Add one.'}</p>}
          {scope && (
            <>
              <h3>{scope.section.label}{scope.id.includes(':') ? `: ${scope.label}` : ''}</h3>
              {scope.section.fields.length === 0 && <p className="sh-setting-desc">Nothing to set here.</p>}
              {[...fieldGroups].map(([g, fields]) => (
                <fieldset key={g} className="group">
                  {g && <legend>{g}</legend>}
                  <div className="field-grid">
                    {fields.map((f) =>
                      isGroup && f.key.join('.') === 'repos' ? (
                        <RepoPicker key="repos" group={groupName} doc={doc} draft={draft} added={addedGroups} repos={Object.keys(doc.repos).concat(added)} onDraft={onDraft} />
                      ) : (
                        <Field key={f.key.join('.')} scope={scope} field={f} draft={draft} onDraft={onDraft} problems={problems} {...(source === 'tenant' && tenantDoc ? { origins: tenantDoc.origins } : {})} {...overriddenAt([...scope.root, ...f.key])} />
                      ),
                    )}
                  </div>
                </fieldset>
              ))}
              {isGroup && !readOnly && (
                <DeleteGroup
                  key={groupName}
                  name={groupName}
                  repos={groupRepos(doc, draft, addedGroups).get(groupName) ?? []}
                  onDelete={() => {
                    onDraft(removeGroup(doc, draft, groupName))
                    setAddedGroups((a) => a.filter((n) => n !== groupName))
                    go(href.settingsPage('groups'))
                  }}
                />
              )}
            </>
          )}
        </div>
      </div>
    )
    // Its own block on a page of its own; inside General's fold, the fold is the block.
    return own ? <div className="sh-advanced sh-field-editor">{layout}</div> : layout
  }

  const sourceRow = (
    <SettingRow name="source" label="Editing" desc={
      source === 'tenant'
        ? `The settings of tenant ${tenantDoc?.tenant ?? ''}, kept in the store.${tenantDoc?.file ? ' A value set here wins over the config file, key by key; an unset field shows the file’s value or the default.' : ' An unset field shows the default.'}`
        : 'The daemon’s config file. Repo profiles, groups, the desk and budgets can also be kept per tenant.'
    }>
      <Segmented label="Settings to edit" value={source} options={SOURCES} onPick={(v) => {
        if (v === source) {
          // Back to the source in force: a switch still being read is dropped.
          loadSeq.current++
          return
        }
        if (ops.length > 0) {
          setNotice({ tone: 'bad', text: 'Save or discard the staged changes before switching.' })
          return
        }
        setNotice(null)
        switchTo(v)
      }} />
    </SettingRow>
  )
  const tenantKeys = tenantDoc ? Object.entries(tenantDoc.origins).filter(([, from]) => from === 'tenant').map(([p]) => p).sort() : []

  let content: ReactNode
  switch (section) {
    case 'general':
      content = (
        <>
          <h2>Budget</h2>
          <SettingRow name="budget" label="Daily cap" desc="Past it Shepherd holds the runs it would start on its own. 0 is no cap." was={was(budgetPath, (v) => money(num(v)))}>
            <Stepper label="daily cap" value={num(staged(budgetPath))} step={5} min={0} format={money} onChange={(n) => stage(budgetPath, n)} />
          </SettingRow>
          <SettingRow name="keep_going" label="Keep going" desc="What it may spend once turned on; at the cap it turns itself off. Turn it on from the sidebar." was={was(capPath, (v) => money(num(v)))}>
            <Stepper label="keep going cap" value={num(staged(capPath))} step={1} min={0} format={money} onChange={(n) => stage(capPath, n)} />
          </SettingRow>
          {source === 'file' && (
            <>
              <h2>Limits</h2>
              <SettingRow name="max_runs" label="Parallel lanes" desc="How many agents may run at once on this machine." was={was(runsPath)}>
                <Stepper label="parallel lanes" value={num(staged(runsPath))} step={1} min={1} format={String} onChange={(n) => stage(runsPath, n)} />
              </SettingRow>
              <h2>Forge</h2>
              <SettingRow name="forge" label="Forge watcher" desc={
                forge === undefined ? 'Reading the poll status…' : forge === 'unknown' ? 'Poll status is not available.' : forge.error ? (
                  <><StatusGlyph glyph="✗" tone="bad" label="Broken" /> {forge.error}</>
                ) : (
                  <><StatusGlyph glyph={polled ? '●' : '○'} tone={polled ? 'ok' : 'idle'} label={polled ? 'Polling' : 'Not polled yet'} /> {polled ? `Polled ${polled} ago` : 'Not polled yet'} · every {pollEvery || 'unset'}</>
                )
              }>
                <a className="sh-btn" href={href.settingsPage('general', 'daemon')}>Configure</a>
              </SettingRow>
            </>
          )}
          <h2>Appearance</h2>
          <SettingRow name="theme" label="Theme" desc="This browser only. Applies now, outside Save.">
            <Segmented label="Theme" value={theme} options={THEMES} onPick={setTheme} />
          </SettingRow>
          <h2>Keyboard</h2>
          <div className="sh-keyref">
            {KEYS.map(([what, keys]) => (
              <div key={what}><span>{what}</span><span><Kbd keys={keys} /></span></div>
            ))}
          </div>
          <details className="sh-advanced" open={scopeId !== undefined}>
            <summary>Daemon and chat</summary>
            {fieldEditor(undefined, false)}
          </details>
        </>
      )
      break
    case 'tenant':
      content = (
        <>
          {sourceRow}
          <h2>Keys this tenant sets</h2>
          {!tenantDoc && <p className="sh-setting-desc">This session cannot read the tenant’s settings, so only the config file is shown.</p>}
          {tenantDoc && tenantKeys.length === 0 && <p className="sh-setting-desc">None: tenant {tenantDoc.tenant} runs on the config file as it is.</p>}
          {tenantDoc && tenantKeys.length > 0 && (
            <ul className="sh-setting-keys" data-component="TenantKeys" aria-label={`Keys tenant ${tenantDoc.tenant} sets`}>
              {tenantKeys.map((k) => <li key={k}><code>{k}</code></li>)}
            </ul>
          )}
          <p className="sh-setting-desc">On the config file, a key the tenant sets is marked Tenant overrides on its own page, with the value in force.</p>
        </>
      )
      break
    case 'groups':
      content = (
        <>
          <p className="sh-setting-desc">A repo is in at most one group. <a href={href.groups()}>See the groups and their work →</a></p>
          {fieldEditor('group')}
        </>
      )
      break
    case 'repos':
      content = (
        <>
          <p className="sh-setting-desc">A repo’s own value is marked Set; an unset field shows what it inherits from the defaults. Override makes it the repo’s own.</p>
          {fieldEditor('repo')}
        </>
      )
      break
    case 'agents':
      content = (
        <>
          <h2>Agents</h2>
          {AGENTS.map((a) => {
            const m = models[a]
            return (
              <div key={a} className="sh-setting" data-component="SettingRow" data-setting={`agent-${a}`}>
                <div>
                  <div className="sh-setting-label">
                    <b>{a}</b>{' '}
                    {typeof m === 'string' && m ? <code className="sh-setting-model" title={m}>{bareModel(m)}</code> : null}
                  </div>
                  <AgentLine agent={a} model={typeof m === 'string' && m ? m : ''} today={today === null ? null : (today.get(a) ?? undefined)} hold={holds.find((h) => h.agent === a)} now={now} />
                </div>
                <a className="sh-btn" href={href.settingsPage('agents', 'defaults')} aria-label={`Configure ${a}`}>Configure</a>
              </div>
            )
          })}
          <h2>Sign-ins</h2>
          <SignInRows now={now} />
          <h2>Models and permission modes</h2>
          {fieldEditor()}
        </>
      )
      break
    case 'workers': {
      const primary = ['cluster', 'primary_worker']
      const primaryNow = String(staged(primary) ?? '')
      content = controllerOn ? (
        <>
          <WorkerList {...(typeof publicURL === 'string' && publicURL ? { controller: publicURL } : {})} />
          <h2>Reading repos</h2>
          <SettingRow
            name="primary-worker"
            label={<label htmlFor="primary-worker">Primary worker</label>}
            desc="The worker a repo’s files are read from first when it is online with the repo. Unset, the worker with the most recent fetch is used. A repo can name its own under Repos; a lane’s files always come from its own worker."
            was={was(primary, (v) => (v ? String(v) : 'none'))}
          >
            <input
              id="primary-worker"
              value={primaryNow}
              placeholder="none"
              spellCheck={false}
              onChange={(e) => {
                const v = e.target.value.trim()
                if (v) stage(primary, v)
                else onDraft(saved(primary) === undefined || saved(primary) === '' ? revert(draft, primary) : unsetValue(draft, primary))
              }}
            />
          </SettingRow>
        </>
      ) : (
        <p className="sh-setting-desc">This daemon is not a controller, so it has no workers. A hosted daemon with <code>cluster.role: controller</code> in its config file is one.</p>
      )
      break
    }
    case 'users':
      content = (
        <>
          {hostedOn ? <DeviceList onSignedOut={() => window.location.reload()} /> : <p className="sh-setting-desc">This daemon is not hosted: the browser signs in with a link from <code>shepherd web</code>, and there are no users or devices to list.</p>}
          <h2>People and roles</h2>
          <p className="sh-setting-desc">Users, their roles in each tenant and their second factor are managed with <code>shepherd user</code> on the daemon’s machine. Listing and changing them here is not built yet.</p>
        </>
      )
      break
    case 'merging':
      content = (
        <>
          <h2>Merging</h2>
          {Object.keys(doc.repos).length === 0 && <p className="sh-setting-desc">No repo is configured yet.</p>}
          {Object.keys(doc.repos).sort().map((r) => {
            const path = ['repos', r, 'autonomy', 'merge']
            const v = String(staged(path) ?? 'human')
            const desc = v === 'agent'
              ? 'An agent arms merge when the pipeline passes; the forge still gates it.'
              : v === 'after_approval'
                ? 'Shepherd merges once a person approves and the checks hold.'
                : 'A person approves each merge request.'
            const over = overriddenAt(path).overridden
            return (
              <SettingRow
                key={r}
                name={`merge-${r}`}
                label={<><code>{r}</code> {groupOf.has(r) && <span className="sh-setting-desc">in {groupOf.get(r)}</span>}</>}
                desc={over ? `${desc} Not in force: this tenant’s settings set it to ${show(over.value)}.` : desc}
                was={was(path, (x) => (x === 'agent' ? 'By an agent' : x === 'after_approval' ? 'After approval' : 'By a person'))}
              >
                <Menu label={`Merging for ${r}`} value={v as 'human' | 'after_approval' | 'agent'} options={[['human', 'By a person'], ['after_approval', 'After approval'], ['agent', 'By an agent']]} onPick={(x) => stage(path, x)} />
              </SettingRow>
            )
          })}
          <ReviewBotsPage embedded />
          <h2>Rules</h2>
          <SettingRow name="rules" label="Rules" desc="What each layer lets an agent do: push, merge, tag and deploy.">
            <a className="sh-btn" href={href.rules()}>Open</a>
          </SettingRow>
          <p className="sh-setting-desc">Merge rules in shadow mode are files on each repo’s base branch. Editing them here is not built yet.</p>
        </>
      )
      break
  }

  // What stays at the foot of every sub-page: the staged changes' bar and the risky-save confirm.
  const foot = (
    <>
      {ops.length > 0 && (
        <StagedBar preview={preview} risky={risky} problems={problems} count={ops.length} canWrite={doc.can_write} why={doc.why} busy={busy} {...(source === 'tenant' ? { file: `tenant ${tenantDoc?.tenant ?? ''} settings` } : {})}
          onDiscard={() => onDraft({})} onSave={save} />
      )}
      <Confirm
        open={asking}
        title="Save changes that give agents more power?"
        confirmLabel={source === 'tenant' ? 'Save' : 'Save and reload'}
        tone="warn"
        onCancel={() => setAsking(false)}
        onConfirm={() => attempt(risky.map((r) => r.path))}
        items={risky.map((r) => (
          <><code>{r.path}</code>: {r.from || '(empty)'} → {r.to || '(empty)'}. {r.why}.</>
        ))}
      />
    </>
  )
  if (own) return <>{own()}{foot}</>

  return (
    <div className="sh-settings" data-component="Settings" data-section={section}>
      <header className="sh-settings-head">
        <h1>{SETTINGS_LABELS[section]}</h1>
        <span className="sh-settings-meta sh-setting-desc" title={`Editing ${doc.path}${doc.missing ? ' (not written yet)' : ''}`}>
          Settings · {workspaces[0] && <>Workspace {workspaces.length === 1 ? workspaces[0].name : `${workspaces.length} workspaces`} · </>}
          {section !== 'tenant' && <>Editing <a href={href.settingsPage('tenant')}>{source === 'tenant' ? `tenant ${tenantDoc?.tenant ?? ''}` : 'the config file'}</a> · </>}
          Changes apply when you press Save · <a href={href.status()}>Status →</a>
        </span>
      </header>
      <div className="sh-settings-body">
        <div className="sh-section">
          <p className="sh-setting-desc sh-settings-lead">{SECTION_DESC[section]}</p>
          {readOnly && <p className="banner tone-warn" role="status">{doc.why ?? 'This session cannot save settings.'} You can still change fields and review the diff.</p>}
          {doc.invalid && doc.invalid.length > 0 && (
            <div className="banner tone-bad" role="alert">
              The file on disk is not a valid config, so what is shown is what the daemon is running on:
              <ul>{doc.invalid.map((p) => <li key={p}>{p}</li>)}</ul>
            </div>
          )}
          {stale && (
            <p className="banner tone-bad" role="alert">
              {source === 'tenant' ? 'The tenant’s settings were saved by someone else since they were read.' : 'config.yaml changed on disk since it was read.'} Nothing was saved.{' '}
              <Button size="small" onClick={load}>Reload it</Button>, then stage your changes again.
            </p>
          )}
          {notice && <p className={`banner tone-${notice.tone === 'ok' ? 'ok' : 'bad'}`} role="status">{notice.text}</p>}
          {content}
        </div>
      </div>
      {foot}
    </div>
  )
}
