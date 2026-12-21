// Package sqlite implements store.Store on SQLite through a pure-Go driver, so the binary
// cross-compiles with CGO_ENABLED=0.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// migrations run in order; each runs once. Append, never edit.
var migrations = []string{
	`CREATE TABLE workspaces (
		id      INTEGER PRIMARY KEY,
		name    TEXT NOT NULL UNIQUE,
		path    TEXT NOT NULL UNIQUE,
		created TEXT NOT NULL
	);
	CREATE TABLE repos (
		id           INTEGER PRIMARY KEY,
		workspace_id INTEGER NOT NULL REFERENCES workspaces(id),
		name         TEXT NOT NULL,
		path         TEXT NOT NULL UNIQUE,
		remote       TEXT NOT NULL DEFAULT '',
		stacks       TEXT NOT NULL DEFAULT '[]',
		created      TEXT NOT NULL,
		UNIQUE (workspace_id, name)
	);
	CREATE TABLE lanes (
		id       INTEGER PRIMARY KEY,
		repo_id  INTEGER NOT NULL REFERENCES repos(id),
		name     TEXT NOT NULL,
		branch   TEXT NOT NULL,
		worktree TEXT NOT NULL,
		state    TEXT NOT NULL,
		created  TEXT NOT NULL,
		UNIQUE (repo_id, name)
	);`,
	// Lanes keep their history: a closed lane frees its name, so uniqueness covers
	// unclosed lanes only. Adds the lane's scope and when it closed.
	`CREATE TABLE lanes_v2 (
		id       INTEGER PRIMARY KEY,
		repo_id  INTEGER NOT NULL REFERENCES repos(id),
		name     TEXT NOT NULL,
		branch   TEXT NOT NULL,
		base     TEXT NOT NULL DEFAULT '',
		worktree TEXT NOT NULL,
		scope    TEXT NOT NULL DEFAULT '[]',
		state    TEXT NOT NULL,
		created  TEXT NOT NULL,
		closed   TEXT NOT NULL DEFAULT ''
	);
	INSERT INTO lanes_v2 (id, repo_id, name, branch, worktree, state, created)
		SELECT id, repo_id, name, branch, worktree, state, created FROM lanes;
	DROP TABLE lanes;
	ALTER TABLE lanes_v2 RENAME TO lanes;
	CREATE UNIQUE INDEX lanes_live_name ON lanes (repo_id, name) WHERE state != 'closed';
	CREATE UNIQUE INDEX lanes_live_worktree ON lanes (worktree) WHERE state != 'closed';`,
	// Agent runs: one agent started in one lane, and what came of it.
	`CREATE TABLE runs (
		id        INTEGER PRIMARY KEY,
		lane_id   INTEGER NOT NULL REFERENCES lanes(id),
		agent     TEXT NOT NULL,
		model     TEXT NOT NULL DEFAULT '',
		prompt    TEXT NOT NULL,
		state     TEXT NOT NULL,
		pid       INTEGER NOT NULL DEFAULT 0,
		log       TEXT NOT NULL,
		start_sha TEXT NOT NULL DEFAULT '',
		end_sha   TEXT NOT NULL DEFAULT '',
		commits   INTEGER NOT NULL DEFAULT 0,
		outside   TEXT NOT NULL DEFAULT '[]',
		exit_code INTEGER,
		error     TEXT NOT NULL DEFAULT '',
		started   TEXT NOT NULL,
		ended     TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX runs_lane ON runs (lane_id);`,
	// The agent's own session id, so a lane keeps its conversation, and the run a
	// continuation follows.
	`ALTER TABLE runs ADD COLUMN session TEXT NOT NULL DEFAULT '';
	ALTER TABLE runs ADD COLUMN parent INTEGER NOT NULL DEFAULT 0;`,
	// What agents tell Shepherd while they work, and the questions they hold for a person.
	`CREATE TABLE events (
		id      INTEGER PRIMARY KEY,
		run_id  INTEGER NOT NULL REFERENCES runs(id),
		kind    TEXT NOT NULL,
		status  TEXT NOT NULL DEFAULT '',
		text    TEXT NOT NULL,
		created TEXT NOT NULL
	);
	CREATE INDEX events_run ON events (run_id);
	CREATE TABLE decisions (
		id             INTEGER PRIMARY KEY,
		run_id         INTEGER NOT NULL REFERENCES runs(id),
		question       TEXT NOT NULL,
		options        TEXT NOT NULL DEFAULT '[]',
		recommendation TEXT NOT NULL DEFAULT '',
		why            TEXT NOT NULL DEFAULT '',
		state          TEXT NOT NULL,
		answer         TEXT NOT NULL DEFAULT '',
		answer_run     INTEGER NOT NULL DEFAULT 0,
		created        TEXT NOT NULL,
		answered       TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX decisions_state ON decisions (state);`,
	// Requests between lanes: an agent's ask_shepherd, and how it was routed and answered.
	`CREATE TABLE requests (
		id         INTEGER PRIMARY KEY,
		from_run   INTEGER NOT NULL REFERENCES runs(id),
		kind       TEXT NOT NULL,
		lane       TEXT NOT NULL DEFAULT '',
		message    TEXT NOT NULL,
		state      TEXT NOT NULL,
		agent      TEXT NOT NULL DEFAULT '',
		target_run INTEGER NOT NULL DEFAULT 0,
		reply      TEXT NOT NULL DEFAULT '',
		reply_run  INTEGER NOT NULL DEFAULT 0,
		depth      INTEGER NOT NULL DEFAULT 1,
		note       TEXT NOT NULL DEFAULT '',
		created    TEXT NOT NULL,
		updated    TEXT NOT NULL
	);
	CREATE INDEX requests_state ON requests (state);`,
	// The feed: what happened across the swarm, in order, for the person's thread.
	// Settings: small values the daemon keeps, such as the front desk's session.
	`CREATE TABLE feed (
		id      INTEGER PRIMARY KEY,
		kind    TEXT NOT NULL,
		text    TEXT NOT NULL,
		ref     INTEGER NOT NULL DEFAULT 0,
		created TEXT NOT NULL
	);
	CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);`,
	// What the forge last said about each lane's branch, so the watcher acts on changes.
	`CREATE TABLE lane_forge (
		lane_id         INTEGER PRIMARY KEY REFERENCES lanes(id),
		mr              INTEGER NOT NULL DEFAULT 0,
		mr_state        TEXT NOT NULL DEFAULT '',
		mr_url          TEXT NOT NULL DEFAULT '',
		pipeline        INTEGER NOT NULL DEFAULT 0,
		pipeline_status TEXT NOT NULL DEFAULT '',
		fix_tries       INTEGER NOT NULL DEFAULT 0,
		updated         TEXT NOT NULL
	);`,
	// Gate failures handed back to a lane's agent before Shepherd would push it.
	`ALTER TABLE lane_forge ADD COLUMN gate_tries INTEGER NOT NULL DEFAULT 0;`,
	// What runs and the front desk cost: dollars where the agent reports them, Copilot's
	// credits as it reports them, by local day.
	`ALTER TABLE runs ADD COLUMN cost_usd REAL NOT NULL DEFAULT 0;
	ALTER TABLE runs ADD COLUMN credits REAL NOT NULL DEFAULT 0;
	CREATE TABLE spend (
		id      INTEGER PRIMARY KEY,
		day     TEXT NOT NULL,
		source  TEXT NOT NULL,
		ref     INTEGER NOT NULL DEFAULT 0,
		usd     REAL NOT NULL DEFAULT 0,
		credits REAL NOT NULL DEFAULT 0,
		created TEXT NOT NULL
	);
	CREATE INDEX spend_day ON spend (day);`,
	// Tag reservations: a version handed to a lane, so no two lanes take the same one.
	`CREATE TABLE reservations (
		id      INTEGER PRIMARY KEY,
		repo_id INTEGER NOT NULL REFERENCES repos(id),
		lane_id INTEGER NOT NULL DEFAULT 0,
		tag     TEXT NOT NULL,
		state   TEXT NOT NULL,
		sha     TEXT NOT NULL DEFAULT '',
		created TEXT NOT NULL
	);
	CREATE UNIQUE INDEX reservations_live ON reservations (repo_id, tag) WHERE state != 'released';
	ALTER TABLE lane_forge ADD COLUMN merge_sha TEXT NOT NULL DEFAULT '';`,
	// Conversations adopted from outside Shepherd: an agent's session, where it resumes.
	`CREATE TABLE conversations (
		id       TEXT PRIMARY KEY,
		agent    TEXT NOT NULL,
		repo_id  INTEGER NOT NULL DEFAULT 0,
		dir      TEXT NOT NULL,
		title    TEXT NOT NULL DEFAULT '',
		branches TEXT NOT NULL DEFAULT '[]',
		file     TEXT NOT NULL DEFAULT '',
		started  TEXT NOT NULL DEFAULT '',
		last     TEXT NOT NULL DEFAULT '',
		imported TEXT NOT NULL
	);`,
	// Who opened each lane, and from where. Lanes from before keep an empty origin,
	// which reads as unknown.
	`ALTER TABLE lanes ADD COLUMN origin_via TEXT NOT NULL DEFAULT '';
	ALTER TABLE lanes ADD COLUMN origin_agent TEXT NOT NULL DEFAULT '';
	ALTER TABLE lanes ADD COLUMN origin_session TEXT NOT NULL DEFAULT '';
	ALTER TABLE lanes ADD COLUMN origin_run INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE lanes ADD COLUMN origin_pid INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE lanes ADD COLUMN origin_dir TEXT NOT NULL DEFAULT '';
	ALTER TABLE lanes ADD COLUMN origin_detail TEXT NOT NULL DEFAULT '';`,
	// The session total an agent reported, for CLIs whose cost counts the whole session,
	// so a continued run records only what it added.
	`ALTER TABLE runs ADD COLUMN session_usd REAL NOT NULL DEFAULT 0;
	ALTER TABLE runs ADD COLUMN session_credits REAL NOT NULL DEFAULT 0;`,
	// The daemon's front-desk conversation, per workspace: what clients replay and
	// resume from by sequence number.
	`CREATE TABLE desk_events (
		seq          INTEGER PRIMARY KEY AUTOINCREMENT,
		workspace_id INTEGER NOT NULL,
		kind         TEXT NOT NULL,
		text         TEXT NOT NULL DEFAULT '',
		turn         INTEGER NOT NULL DEFAULT 0,
		origin       TEXT NOT NULL DEFAULT '',
		created      TEXT NOT NULL
	);
	CREATE INDEX desk_events_ws ON desk_events (workspace_id, seq);`,
	// Projects: a brief with an author and an approval, and a request's project and typed
	// fields. The request columns are nullable, so a row from before reads as empty. Spend
	// needs no column: a run's repo is its lane's, and a project is its repos.
	`CREATE TABLE project_briefs (
		id          INTEGER PRIMARY KEY,
		project     TEXT NOT NULL,
		text        TEXT NOT NULL,
		state       TEXT NOT NULL,
		drafted_by  TEXT NOT NULL,
		approved_by TEXT,
		created     TEXT NOT NULL,
		approved_at TEXT
	);
	CREATE INDEX project_briefs_project ON project_briefs (project, id);
	CREATE UNIQUE INDEX project_briefs_one_approved ON project_briefs (project) WHERE state = 'approved';
	CREATE UNIQUE INDEX project_briefs_one_draft ON project_briefs (project) WHERE state = 'draft';
	ALTER TABLE requests ADD COLUMN project TEXT;
	ALTER TABLE requests ADD COLUMN from_project TEXT;
	ALTER TABLE requests ADD COLUMN evidence TEXT;
	ALTER TABLE requests ADD COLUMN touches TEXT;
	ALTER TABLE requests ADD COLUMN version TEXT;
	CREATE INDEX requests_project ON requests (project) WHERE project IS NOT NULL;
	CREATE INDEX spend_ref ON spend (ref) WHERE ref != 0;`,
	// Usage: the tokens and context size of each agent run and front desk turn, beside
	// the dollars in spend. Counts an agent CLI does not report stay 0. A run has one row.
	`CREATE TABLE usage (
		id                    INTEGER PRIMARY KEY,
		day                   TEXT NOT NULL,
		kind                  TEXT NOT NULL,
		run_id                INTEGER NOT NULL DEFAULT 0,
		workspace_id          INTEGER NOT NULL DEFAULT 0,
		turn                  INTEGER NOT NULL DEFAULT 0,
		agent                 TEXT NOT NULL,
		model                 TEXT NOT NULL DEFAULT '',
		context_window        INTEGER NOT NULL DEFAULT 0,
		requests              INTEGER NOT NULL DEFAULT 0,
		input_tokens          INTEGER NOT NULL DEFAULT 0,
		cache_read_tokens     INTEGER NOT NULL DEFAULT 0,
		cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
		output_tokens         INTEGER NOT NULL DEFAULT 0,
		peak_context          INTEGER NOT NULL DEFAULT 0,
		compactions           INTEGER NOT NULL DEFAULT 0,
		cost_usd              REAL NOT NULL DEFAULT 0,
		credits               REAL NOT NULL DEFAULT 0,
		created               TEXT NOT NULL
	);
	CREATE INDEX usage_day ON usage (day);
	CREATE UNIQUE INDEX usage_run ON usage (run_id) WHERE run_id != 0;`,
	// Web sessions: browser sessions that outlive a daemon restart. Keyed by the SHA-256
	// of the cookie value (hex): the value itself is never stored. port is the listen port
	// the session's cookie is named for.
	`CREATE TABLE web_sessions (
		hash      TEXT PRIMARY KEY,
		csrf      TEXT NOT NULL,
		port      TEXT NOT NULL DEFAULT '',
		created   TEXT NOT NULL,
		last_seen TEXT NOT NULL,
		expires   TEXT NOT NULL
	);`,
	// Run diagnoses: why a run, or the push of its work, went wrong. A run may have
	// several; the newest is the headline. fixes and files are JSON.
	`CREATE TABLE run_diagnoses (
		id        INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id    INTEGER NOT NULL,
		kind      TEXT NOT NULL,
		summary   TEXT NOT NULL,
		evidence  TEXT NOT NULL DEFAULT '',
		command   TEXT NOT NULL DEFAULT '',
		exit_code INTEGER,
		files     TEXT NOT NULL DEFAULT '[]',
		log       TEXT NOT NULL DEFAULT '',
		reset_at  TEXT NOT NULL DEFAULT '',
		fixes     TEXT NOT NULL DEFAULT '[]',
		created   TEXT NOT NULL
	);
	CREATE INDEX run_diagnoses_run ON run_diagnoses (run_id, id);`,
	// A failed or stopped run the person has dismissed from the board: when, or '' for
	// one not dismissed. The run, its log and its record stay.
	`ALTER TABLE runs ADD COLUMN dismissed TEXT NOT NULL DEFAULT '';`,
	// When the forge says the merge request was created and last updated, and its head
	// pipeline started and finished: '' for not known.
	`ALTER TABLE lane_forge ADD COLUMN mr_created TEXT NOT NULL DEFAULT '';
	ALTER TABLE lane_forge ADD COLUMN mr_updated TEXT NOT NULL DEFAULT '';
	ALTER TABLE lane_forge ADD COLUMN pipeline_started TEXT NOT NULL DEFAULT '';
	ALTER TABLE lane_forge ADD COLUMN pipeline_finished TEXT NOT NULL DEFAULT '';`,
	// A repo the person stopped managing: when, or '' for a managed one. The row and
	// its lanes, runs and history stay; Repos hides it.
	`ALTER TABLE repos ADD COLUMN removed TEXT NOT NULL DEFAULT '';`,
	// The next-up list: work that is planned but may have no lane. lane_id is the link
	// to the lane opened for it (0: none); state is what was chosen, and started and done
	// are derived from the link.
	`CREATE TABLE next_items (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		title   TEXT NOT NULL,
		repo    TEXT NOT NULL DEFAULT '',
		plan    TEXT NOT NULL DEFAULT '',
		lane    TEXT NOT NULL DEFAULT '',
		lane_id INTEGER NOT NULL DEFAULT 0,
		mr      TEXT NOT NULL DEFAULT '',
		state   TEXT NOT NULL,
		rank    INTEGER NOT NULL,
		source  TEXT NOT NULL,
		note    TEXT NOT NULL DEFAULT '',
		created TEXT NOT NULL,
		updated TEXT NOT NULL,
		done_at TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX next_items_state ON next_items (state, rank);`,
	// What Shepherd's own gate run said about one commit of a lane, so "the gate passed on
	// this head" can be told from a pass on an earlier commit. source is who ran it.
	`CREATE TABLE gate_results (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		lane_id INTEGER NOT NULL REFERENCES lanes(id),
		sha     TEXT NOT NULL,
		gate    TEXT NOT NULL,
		passed  INTEGER NOT NULL,
		at      TEXT NOT NULL,
		source  TEXT NOT NULL
	);
	CREATE INDEX gate_results_lane ON gate_results (lane_id, id);`,
	`CREATE TABLE keep_going (
		workspace_id   INTEGER PRIMARY KEY REFERENCES workspaces(id),
		on_            INTEGER NOT NULL DEFAULT 0,
		since          TEXT NOT NULL DEFAULT '',
		by             TEXT NOT NULL DEFAULT '',
		spent_at_start REAL NOT NULL DEFAULT 0,
		reason_off     TEXT NOT NULL DEFAULT '',
		off_at         TEXT NOT NULL DEFAULT '',
		last_action    TEXT NOT NULL DEFAULT '',
		cap_usd        REAL NOT NULL DEFAULT 0,
		max_runs       INTEGER NOT NULL DEFAULT 0,
		idle_hours     REAL NOT NULL DEFAULT 0
	);
	CREATE TABLE keep_going_starts (
		lane_id INTEGER NOT NULL,
		day     TEXT NOT NULL,
		n       INTEGER NOT NULL,
		PRIMARY KEY (lane_id, day)
	);`,
	// Topics: a name for a matter the thread discusses, and links from the things that
	// belong to it (docs/topics.md). A thing has one link; merged_into keeps an old id
	// resolving.
	`CREATE TABLE topics (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		title       TEXT NOT NULL,
		status      TEXT NOT NULL DEFAULT 'open',
		summary     TEXT NOT NULL DEFAULT '',
		source      TEXT NOT NULL,
		created     TEXT NOT NULL,
		updated     TEXT NOT NULL,
		cleared_at  TEXT NOT NULL DEFAULT '',
		merged_into INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE topic_links (
		topic_id INTEGER NOT NULL REFERENCES topics(id),
		kind     TEXT NOT NULL,
		ref      TEXT NOT NULL,
		by       TEXT NOT NULL,
		created  TEXT NOT NULL,
		PRIMARY KEY (kind, ref)
	);
	CREATE INDEX topic_links_topic ON topic_links (topic_id);`,
	// Cost estimates: a run's cost_usd is the agent's own price-table figure, not a
	// bill, when cost_estimated is 1 (a hosted OpenCode model: a model id with a slash
	// that is not local/). Earlier runs and usage records are marked by the same rule.
	`ALTER TABLE runs ADD COLUMN cost_estimated INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE usage ADD COLUMN cost_estimated INTEGER NOT NULL DEFAULT 0;
	UPDATE runs SET cost_estimated = 1
		WHERE agent = 'opencode' AND model LIKE '%/%' AND model NOT LIKE 'local/%';
	UPDATE usage SET cost_estimated = 1
		WHERE agent = 'opencode' AND model LIKE '%/%' AND model NOT LIKE 'local/%';`,
	// Whether the forge says the open merge request is approved, and the status of its
	// head pipeline's approval job ('' for none).
	`ALTER TABLE lane_forge ADD COLUMN approved INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE lane_forge ADD COLUMN require_approval TEXT NOT NULL DEFAULT '';`,
	// Desk questions: what the front desk asked the person, tracked until answered or
	// skipped (docs/desk-questions.md). turn is the desk turn it was asked in.
	`CREATE TABLE desk_questions (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		workspace_id  INTEGER NOT NULL DEFAULT 0,
		turn          INTEGER NOT NULL DEFAULT 0,
		topic_id      INTEGER NOT NULL DEFAULT 0,
		text          TEXT NOT NULL,
		state         TEXT NOT NULL DEFAULT 'open',
		answered_turn INTEGER NOT NULL DEFAULT 0,
		created       TEXT NOT NULL,
		closed        TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX desk_questions_state ON desk_questions (workspace_id, state);`,
	// Items the front desk registered from chat before the chat source existed were
	// stored as 'desk' and counted as waiting on the person. The desk added them as
	// planned work without being asked, so planned ones are relabelled 'chat'.
	`UPDATE next_items SET source = 'chat' WHERE source = 'desk' AND state = 'planned';`,
	// The review threads already handed back to a lane's agent for its open request, so a
	// restart does not hand them back again.
	`ALTER TABLE lane_forge ADD COLUMN threads_seen TEXT NOT NULL DEFAULT '';`,
	// Artifacts: files of a lane the person may want to read, their versions and what
	// they are tied to. intent_by is who chose the intent.
	`CREATE TABLE artifacts (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		workspace_id INTEGER NOT NULL DEFAULT 0,
		repo_id      INTEGER NOT NULL DEFAULT 0,
		lane_id      INTEGER NOT NULL,
		run_id       INTEGER NOT NULL DEFAULT 0,
		path         TEXT NOT NULL,
		title        TEXT NOT NULL DEFAULT '',
		kind         TEXT NOT NULL DEFAULT 'other',
		source       TEXT NOT NULL,
		intent       TEXT NOT NULL DEFAULT 'undecided',
		intent_by    TEXT NOT NULL DEFAULT 'default',
		state        TEXT NOT NULL DEFAULT 'live',
		sha256       TEXT NOT NULL DEFAULT '',
		size         INTEGER NOT NULL DEFAULT 0,
		pinned       INTEGER NOT NULL DEFAULT 0,
		created      TEXT NOT NULL,
		updated      TEXT NOT NULL,
		closed       TEXT NOT NULL DEFAULT '',
		UNIQUE (lane_id, path)
	);
	CREATE INDEX artifacts_workspace_state ON artifacts (workspace_id, state);
	CREATE INDEX artifacts_run ON artifacts (run_id);
	CREATE TABLE artifact_versions (
		artifact_id INTEGER NOT NULL REFERENCES artifacts(id),
		sha256      TEXT NOT NULL,
		size        INTEGER NOT NULL DEFAULT 0,
		run_id      INTEGER NOT NULL DEFAULT 0,
		seen        TEXT NOT NULL,
		snapshotted TEXT NOT NULL DEFAULT '',
		UNIQUE (artifact_id, sha256)
	);
	CREATE TABLE artifact_links (
		artifact_id INTEGER NOT NULL REFERENCES artifacts(id),
		kind        TEXT NOT NULL,
		ref         TEXT NOT NULL,
		created     TEXT NOT NULL,
		UNIQUE (artifact_id, kind, ref)
	);
	CREATE INDEX artifact_links_ref ON artifact_links (kind, ref);`,
	// Next-up guards: the acceptance line, the items an
	// item waits on (ids, comma separated), the one-line "done?" suggestion with when it
	// was made, and when the weekly re-check last ran.
	`ALTER TABLE next_items ADD COLUMN done_when  TEXT NOT NULL DEFAULT '';
	ALTER TABLE next_items ADD COLUMN depends_on TEXT NOT NULL DEFAULT '';
	ALTER TABLE next_items ADD COLUMN suggestion TEXT NOT NULL DEFAULT '';
	ALTER TABLE next_items ADD COLUMN suggested  TEXT NOT NULL DEFAULT '';
	ALTER TABLE next_items ADD COLUMN checked    TEXT NOT NULL DEFAULT '';`,
	// Why Shepherd interrupted a run on purpose ('restart'), and the starts that wait for
	// the daemon's next start.
	`ALTER TABLE runs ADD COLUMN reason TEXT NOT NULL DEFAULT '';
	CREATE TABLE held_starts (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		request TEXT NOT NULL,
		why     TEXT NOT NULL DEFAULT '',
		auto    INTEGER NOT NULL DEFAULT 0,
		created TEXT NOT NULL
	);`,
	// Crook's verdict log. at is fixed-width UTC text so it sorts and compares as text.
	`CREATE TABLE crook_verdicts (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		at           TEXT NOT NULL,
		action       TEXT NOT NULL,
		actor        TEXT NOT NULL,
		kind         TEXT NOT NULL,
		rule         TEXT NOT NULL,
		rule_version INTEGER NOT NULL DEFAULT 1,
		stage        TEXT NOT NULL DEFAULT '',
		reason       TEXT NOT NULL DEFAULT '',
		repo         TEXT NOT NULL DEFAULT '',
		lane         TEXT NOT NULL DEFAULT '',
		run_id       INTEGER NOT NULL DEFAULT 0,
		facts        TEXT NOT NULL DEFAULT '{}'
	);
	CREATE INDEX crook_verdicts_at ON crook_verdicts (at);
	CREATE INDEX crook_verdicts_rule ON crook_verdicts (rule, at);
	CREATE INDEX crook_verdicts_run ON crook_verdicts (run_id);
	CREATE INDEX crook_verdicts_lane ON crook_verdicts (lane);`,
	// Muster: the upkeep pass's findings and applied fixes, which are also its log; and
	// the links a desk question carries to what it is about.
	`CREATE TABLE muster_items (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		key          TEXT NOT NULL UNIQUE,
		kind         TEXT NOT NULL,
		subject_kind TEXT NOT NULL,
		subject_id   INTEGER NOT NULL DEFAULT 0,
		repo         TEXT NOT NULL DEFAULT '',
		reason       TEXT NOT NULL DEFAULT '',
		fix          TEXT NOT NULL DEFAULT '',
		fix_arg      TEXT NOT NULL DEFAULT '',
		before       TEXT NOT NULL DEFAULT '',
		state        TEXT NOT NULL DEFAULT 'open',
		auto         INTEGER NOT NULL DEFAULT 0,
		created      TEXT NOT NULL,
		updated      TEXT NOT NULL,
		applied      TEXT NOT NULL DEFAULT '',
		undo_until   TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX muster_items_state ON muster_items (state, id);
	ALTER TABLE desk_questions ADD COLUMN repo    TEXT NOT NULL DEFAULT '';
	ALTER TABLE desk_questions ADD COLUMN lane_id INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE desk_questions ADD COLUMN next_id INTEGER NOT NULL DEFAULT 0;`,
	// Check files: test files the person approved as the definition of done. Pinned to
	// the blob and base commit approved; a live row (released = '') makes the path
	// untouchable by any lane. Released rows stay as history.
	`CREATE TABLE check_files (
		id          INTEGER PRIMARY KEY,
		repo_id     INTEGER NOT NULL REFERENCES repos(id),
		path        TEXT NOT NULL,
		blob        TEXT NOT NULL,
		base_commit TEXT NOT NULL,
		item_id     INTEGER NOT NULL DEFAULT 0,
		set_name    TEXT NOT NULL DEFAULT '',
		approved    TEXT NOT NULL,
		approved_by TEXT NOT NULL,
		released    TEXT NOT NULL DEFAULT '',
		release_why TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX check_files_live ON check_files (repo_id, path) WHERE released = '';`,

	// The owner account of a hosted daemon: one password hash, its second factors (the
	// secret sealed with a key kept outside the database), single-use recovery codes
	// (hashes only), and device tokens (hashes only) for the CLI.
	`CREATE TABLE IF NOT EXISTS owner_account (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		password_hash TEXT NOT NULL,
		created TEXT NOT NULL,
		updated TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS account_factors (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		label TEXT NOT NULL,
		secret BLOB NOT NULL,
		created TEXT NOT NULL,
		last_step INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS account_recovery (
		id TEXT PRIMARY KEY,
		hash TEXT NOT NULL,
		used INTEGER NOT NULL DEFAULT 0,
		seq INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS device_tokens (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		hash TEXT NOT NULL UNIQUE,
		created TEXT NOT NULL,
		last_used TEXT NOT NULL,
		expires TEXT NOT NULL
	);`,
	// The desk log: what each desk turn started with, kept apart from the conversation
	// so trimming it does not take the log's history.
	`CREATE TABLE desk_turn_log (
		workspace_id INTEGER NOT NULL,
		turn         INTEGER NOT NULL,
		started_by   TEXT NOT NULL DEFAULT '',
		topic        TEXT NOT NULL DEFAULT '',
		waiting      INTEGER,
		events       TEXT NOT NULL DEFAULT '[]',
		created      TEXT NOT NULL,
		PRIMARY KEY (workspace_id, turn)
	);`,
	// The review threads of an approved request that only the follow-through owner's
	// threads hold up under after_approval, raised to the person.
	`ALTER TABLE lane_forge ADD COLUMN owner_blocking TEXT NOT NULL DEFAULT '';`,
	// Files the person put in desk messages; the bytes live in the attachments directory
	// under their hash. turn is 0 until a message takes the file.
	`CREATE TABLE desk_attachments (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		workspace_id INTEGER NOT NULL,
		turn         INTEGER NOT NULL DEFAULT 0,
		sha          TEXT NOT NULL,
		name         TEXT NOT NULL,
		mime         TEXT NOT NULL,
		kind         TEXT NOT NULL,
		size         INTEGER NOT NULL,
		created      TEXT NOT NULL
	);
	CREATE INDEX desk_attachments_turn ON desk_attachments (workspace_id, turn);`,
	// Cluster members on a hub and their link credentials (docs/cluster.md). A credential
	// is kept as a hash. A member's enrolment code is a hash too, with its end time.
	`CREATE TABLE cluster_members (
		name         TEXT PRIMARY KEY,
		daemon_id    TEXT NOT NULL DEFAULT '',
		pending_id   TEXT NOT NULL DEFAULT '',
		code_hash    TEXT NOT NULL DEFAULT '',
		code_until   TEXT NOT NULL DEFAULT '',
		version      TEXT NOT NULL DEFAULT '',
		api_level    INTEGER NOT NULL DEFAULT 0,
		capabilities TEXT NOT NULL DEFAULT '[]',
		created      TEXT NOT NULL,
		last_seen    TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE member_credentials (
		id      TEXT PRIMARY KEY,
		member  TEXT NOT NULL REFERENCES cluster_members(name) ON DELETE CASCADE,
		hash    TEXT NOT NULL UNIQUE,
		created TEXT NOT NULL
	);`,
	// Tenants: the team a row belongs to. Every store starts with one, `default` (id 1),
	// and every existing row is put in it, so a tenant of one is Shepherd as it was. Each
	// root table (tenancy.go) gets tenant_id; child tables reach a tenant through their
	// parent. The column has no REFERENCES clause because SQLite refuses one on an added
	// column with a non-null default; TestTenancyClassification checks it instead.
	`CREATE TABLE tenants (
		id      INTEGER PRIMARY KEY,
		slug    TEXT NOT NULL UNIQUE,
		name    TEXT NOT NULL,
		created TEXT NOT NULL
	);
	INSERT INTO tenants (id, slug, name, created)
		VALUES (1, 'default', 'Default', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));
	ALTER TABLE workspaces      ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE settings        ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE feed            ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE spend           ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE conversations   ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE project_briefs  ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE usage           ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE next_items      ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE held_starts     ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE topics          ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE crook_verdicts  ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE muster_items    ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE cluster_members ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 1;
	CREATE INDEX workspaces_tenant      ON workspaces (tenant_id);
	CREATE INDEX settings_tenant        ON settings (tenant_id);
	CREATE INDEX feed_tenant            ON feed (tenant_id, id);
	CREATE INDEX spend_tenant           ON spend (tenant_id, day);
	CREATE INDEX conversations_tenant   ON conversations (tenant_id);
	CREATE INDEX project_briefs_tenant  ON project_briefs (tenant_id);
	CREATE INDEX usage_tenant           ON usage (tenant_id, day);
	CREATE INDEX next_items_tenant      ON next_items (tenant_id, state, rank);
	CREATE INDEX held_starts_tenant     ON held_starts (tenant_id);
	CREATE INDEX topics_tenant          ON topics (tenant_id);
	CREATE INDEX crook_verdicts_tenant  ON crook_verdicts (tenant_id, at);
	CREATE INDEX muster_items_tenant    ON muster_items (tenant_id, state, id);
	CREATE INDEX cluster_members_tenant ON cluster_members (tenant_id);`,
	// Users in place of the one owner account. A user is one person across tenants: a
	// password hash, aliases (how they sign in: `local` and their name for a password),
	// and a membership with a role per tenant. The owner account becomes user 1, `owner`,
	// with the owner role in `default`, and every second factor, recovery code, device
	// token and browser session is the owner's, so nobody signs in again. The account
	// table goes: users is the one place a password is kept. user_id has no REFERENCES
	// clause for the same reason as tenant_id; deleting a user deletes those rows itself.
	`CREATE TABLE users (
		id            INTEGER PRIMARY KEY,
		name          TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL DEFAULT '',
		created       TEXT NOT NULL,
		updated       TEXT NOT NULL
	);
	CREATE TABLE user_aliases (
		user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
		method  TEXT NOT NULL,
		subject TEXT NOT NULL,
		PRIMARY KEY (method, subject)
	);
	CREATE INDEX user_aliases_user ON user_aliases (user_id);
	CREATE TABLE memberships (
		user_id   INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
		tenant_id INTEGER NOT NULL REFERENCES tenants (id),
		role      TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member', 'viewer')),
		PRIMARY KEY (user_id, tenant_id)
	);
	CREATE INDEX memberships_tenant ON memberships (tenant_id);
	INSERT INTO users (id, name, password_hash, created, updated)
		SELECT 1, 'owner', password_hash, created, updated FROM owner_account WHERE id = 1;
	INSERT INTO user_aliases (user_id, method, subject) SELECT id, 'local', name FROM users;
	INSERT INTO memberships (user_id, tenant_id, role) SELECT id, 1, 'owner' FROM users;
	DROP TABLE owner_account;
	ALTER TABLE account_factors  ADD COLUMN user_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE account_recovery ADD COLUMN user_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE device_tokens    ADD COLUMN user_id INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE web_sessions     ADD COLUMN user_id INTEGER NOT NULL DEFAULT 1;
	CREATE INDEX account_factors_user  ON account_factors (user_id);
	CREATE INDEX account_recovery_user ON account_recovery (user_id, seq);
	CREATE INDEX device_tokens_user    ON device_tokens (user_id);
	CREATE INDEX web_sessions_user     ON web_sessions (user_id);`,
	// Who acted. A run records the user who started it (0: Shepherd itself, or the
	// operator token), so its worker token acts as them; a Crook verdict records the user
	// its actor acted for. Neither has a REFERENCES clause: a removed user's runs and
	// verdicts keep the id, as the log of who did what.
	`ALTER TABLE runs ADD COLUMN started_by INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE crook_verdicts ADD COLUMN user_id INTEGER NOT NULL DEFAULT 0;`,
	// Whose own worker each is, by user id: a new lane in a repo goes to the person's own
	// worker first. 0 is nobody's. No REFERENCES clause, as for runs.started_by.
	`ALTER TABLE cluster_members ADD COLUMN owner INTEGER NOT NULL DEFAULT 0;`,
	// What a controller keeps of its workers' events: which of each worker's feed items it
	// has filed in the tenant's feed (by the worker, the source of its ids, its daemon id
	// and feed epoch, and the item's own id, so a repeat files nothing), and which lanes
	// live on which worker. Both are the worker's tenant's.
	`CREATE TABLE worker_feed (
		worker    TEXT NOT NULL,
		source    TEXT NOT NULL,
		seq       INTEGER NOT NULL,
		tenant_id INTEGER NOT NULL DEFAULT 1,
		filed     TEXT NOT NULL,
		PRIMARY KEY (worker, source, seq)
	);
	CREATE INDEX worker_feed_tenant ON worker_feed (tenant_id);
	CREATE TABLE worker_lanes (
		worker    TEXT NOT NULL,
		lane      INTEGER NOT NULL,
		name      TEXT NOT NULL,
		origin    TEXT NOT NULL DEFAULT '',
		tenant_id INTEGER NOT NULL DEFAULT 1,
		updated   TEXT NOT NULL,
		PRIMARY KEY (worker, lane)
	);
	CREATE INDEX worker_lanes_tenant ON worker_lanes (tenant_id);`,
	// Each tenant's own settings (repo profiles, groups, models, keep-going and desk), a
	// YAML document over config.yaml's (store.SettingsStore). One row per tenant; version
	// counts its saves, so a save over another is refused.
	`CREATE TABLE tenant_settings (
		tenant_id  INTEGER PRIMARY KEY REFERENCES tenants (id),
		doc        TEXT NOT NULL,
		version    INTEGER NOT NULL,
		updated    TEXT NOT NULL,
		updated_by TEXT NOT NULL DEFAULT ''
	);`,
	// Projects are renamed groups: a group's briefs, and a request's receiving and asking
	// group. The index names follow; the rows are unchanged.
	`ALTER TABLE project_briefs RENAME TO group_briefs;
	ALTER TABLE group_briefs RENAME COLUMN project TO group_name;
	DROP INDEX project_briefs_project;
	DROP INDEX project_briefs_one_approved;
	DROP INDEX project_briefs_one_draft;
	DROP INDEX project_briefs_tenant;
	CREATE INDEX group_briefs_group ON group_briefs (group_name, id);
	CREATE UNIQUE INDEX group_briefs_one_approved ON group_briefs (group_name) WHERE state = 'approved';
	CREATE UNIQUE INDEX group_briefs_one_draft ON group_briefs (group_name) WHERE state = 'draft';
	CREATE INDEX group_briefs_tenant ON group_briefs (tenant_id);
	DROP INDEX requests_project;
	ALTER TABLE requests RENAME COLUMN project TO to_group;
	ALTER TABLE requests RENAME COLUMN from_project TO from_group;
	CREATE INDEX requests_group ON requests (to_group) WHERE to_group IS NOT NULL;`,
	// A desk question shaped like a decision: the options the person can pick (a JSON
	// array) and the desk's recommendation; the person's answer in their words; and
	// whether Shepherd recorded it from the reply's "Needs you" section because the desk
	// did not (docs/desk-questions.md).
	`ALTER TABLE desk_questions ADD COLUMN options        TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE desk_questions ADD COLUMN recommendation TEXT NOT NULL DEFAULT '';
	ALTER TABLE desk_questions ADD COLUMN answer         TEXT NOT NULL DEFAULT '';
	ALTER TABLE desk_questions ADD COLUMN auto           INTEGER NOT NULL DEFAULT 0;`,
	// What a desk turn touched, as Shepherd derived it from the tools the desk called: its
	// groups, repos, lanes and workers (store.TurnLabels as JSON), on the turn's end
	// event; '' for none.
	`ALTER TABLE desk_events ADD COLUMN labels TEXT NOT NULL DEFAULT '';`,
}

// DB is a SQLite-backed store.Store.
type DB struct {
	db *sql.DB
	// tenant scopes every query to one tenant (ForTenant); 0 is unscoped.
	tenant int64
}

var _ store.Store = (*DB)(nil)

// Open opens or creates the database at path and brings its schema up to date.
func Open(ctx context.Context, path string) (*DB, error) { return OpenNotify(ctx, path, nil) }

// OpenNotify is Open, calling migrating (when not nil) before each schema migration it
// applies, with its step and the number of steps, so a caller can say a slow start is a
// migration.
func OpenNotify(ctx context.Context, path string, migrating func(step, steps int)) (*DB, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One writer keeps SQLite's locking simple; the daemon is the only client.
	db.SetMaxOpenConns(1)
	s := &DB{db: db}
	if err := s.migrate(ctx, migrating); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	return s, nil
}

func (s *DB) migrate(ctx context.Context, migrating func(step, steps int)) error {
	var v int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("schema version %d is newer than this binary knows (%d)", v, len(migrations))
	}
	for i := v; i < len(migrations); i++ {
		if migrating != nil {
			migrating(i-v+1, len(migrations)-v)
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *DB) Driver() string { return "sqlite" }

// Close closes the database. A tenant's view (ForTenant) shares it and closes nothing.
func (s *DB) Close() error {
	if s.tenant != 0 {
		return nil
	}
	return s.db.Close()
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func parseTime(v string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, v)
	return t
}

func (s *DB) SaveWorkspace(ctx context.Context, ws store.Workspace, repos []store.Repo) (store.Workspace, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.Workspace{}, err
	}
	defer tx.Rollback()

	if s.tenant != 0 {
		// Paths stay unique across tenants: a workspace or repo path of another tenant's
		// is a conflict, never taken over.
		var other int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspaces WHERE path = ? AND tenant_id != ?`, ws.Path, s.tenant).Scan(&other); err != nil {
			return store.Workspace{}, err
		}
		for _, r := range repos {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM repos r JOIN workspaces w ON w.id = r.workspace_id WHERE r.path = ? AND w.tenant_id != ?`, r.Path, s.tenant).Scan(&n); err != nil {
				return store.Workspace{}, err
			}
			other += n
		}
		if other > 0 {
			return store.Workspace{}, fmt.Errorf("%w: workspace %q: a path is already another team's", store.ErrConflict, ws.Name)
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO workspaces (name, path, created, tenant_id) VALUES (?, ?, ?, ?)
		ON CONFLICT (path) DO UPDATE SET name = excluded.name`,
		ws.Name, ws.Path, now(), s.newRowTenant())
	if err != nil {
		return store.Workspace{}, fmt.Errorf("save workspace %q: %w", ws.Name, err)
	}
	var out store.Workspace
	var created string
	err = tx.QueryRowContext(ctx, `SELECT id, name, path, created FROM workspaces WHERE path = ?`, ws.Path).
		Scan(&out.ID, &out.Name, &out.Path, &created)
	if err != nil {
		return store.Workspace{}, err
	}
	out.Created = parseTime(created)

	for _, r := range repos {
		stacks, err := json.Marshal(nonNil(r.Stacks))
		if err != nil {
			return store.Workspace{}, err
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO repos (workspace_id, name, path, remote, stacks, created) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (path) DO UPDATE SET
				workspace_id = excluded.workspace_id, name = excluded.name,
				remote = excluded.remote, stacks = excluded.stacks, removed = ''`,
			out.ID, r.Name, r.Path, r.Remote, string(stacks), now())
		if err != nil {
			return store.Workspace{}, fmt.Errorf("save repo %q: %w", r.Name, err)
		}
	}
	return out, tx.Commit()
}

func (s *DB) Workspaces(ctx context.Context) ([]store.Workspace, error) {
	cond, args := s.in("workspaces")
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, path, created FROM workspaces WHERE 1 = 1`+cond+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Workspace
	for rows.Next() {
		var w store.Workspace
		var created string
		if err := rows.Scan(&w.ID, &w.Name, &w.Path, &created); err != nil {
			return nil, err
		}
		w.Created = parseTime(created)
		out = append(out, w)
	}
	return out, rows.Err()
}

// Repos returns the workspace's managed repos.
func (s *DB) Repos(ctx context.Context, workspaceID int64) ([]store.Repo, error) {
	return s.repos(ctx, workspaceID, `AND removed = ''`)
}

// AllRepos returns the workspace's repos, removed ones included.
func (s *DB) AllRepos(ctx context.Context, workspaceID int64) ([]store.Repo, error) {
	return s.repos(ctx, workspaceID, ``)
}

const repoCols = `id, workspace_id, name, path, remote, stacks, created, removed`

func scanRepo(sc interface{ Scan(...any) error }) (store.Repo, error) {
	var r store.Repo
	var stacks, created, removed string
	if err := sc.Scan(&r.ID, &r.WorkspaceID, &r.Name, &r.Path, &r.Remote, &stacks, &created, &removed); err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(stacks), &r.Stacks); err != nil {
		return r, fmt.Errorf("repo %q stacks: %w", r.Name, err)
	}
	r.Created = parseTime(created)
	if removed != "" {
		t := parseTime(removed)
		r.Removed = &t
	}
	return r, nil
}

func (s *DB) repos(ctx context.Context, workspaceID int64, where string) ([]store.Repo, error) {
	cond, args := s.in("repos")
	rows, err := s.db.QueryContext(ctx, `SELECT `+repoCols+` FROM repos WHERE workspace_id = ? `+where+cond+` ORDER BY name`, append([]any{workspaceID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Repo
	for rows.Next() {
		r, err := scanRepo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *DB) SetRepoRemoved(ctx context.Context, id int64, at *time.Time) error {
	v := ""
	if at != nil {
		v = at.UTC().Format(time.RFC3339Nano)
	}
	cond, args := s.in("repos")
	res, err := s.db.ExecContext(ctx, `UPDATE repos SET removed = ? WHERE id = ?`+cond, append([]any{v, id}, args...)...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

const laneCols = `id, repo_id, name, branch, base, worktree, scope, state, created, closed,
	origin_via, origin_agent, origin_session, origin_run, origin_pid, origin_dir, origin_detail`

func scanLane(sc interface{ Scan(...any) error }) (store.Lane, error) {
	var l store.Lane
	var scope, created, closed string
	o := &l.Origin
	if err := sc.Scan(&l.ID, &l.RepoID, &l.Name, &l.Branch, &l.Base, &l.Worktree, &scope, &l.State, &created, &closed,
		&o.Via, &o.Agent, &o.Session, &o.Run, &o.PID, &o.Dir, &o.Detail); err != nil {
		return l, err
	}
	if err := json.Unmarshal([]byte(scope), &l.Scope); err != nil {
		return l, fmt.Errorf("lane %q scope: %w", l.Name, err)
	}
	l.Created = parseTime(created)
	if closed != "" {
		t := parseTime(closed)
		l.Closed = &t
	}
	return l, nil
}

// Lanes returns a repo's lanes that are not closed.
func (s *DB) Lanes(ctx context.Context, repoID int64) ([]store.Lane, error) {
	cond, args := s.in("lanes")
	rows, err := s.db.QueryContext(ctx, `SELECT `+laneCols+`
		FROM lanes WHERE repo_id = ? AND state != ?`+cond+` ORDER BY name`, append([]any{repoID, store.LaneClosed}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Lane
	for rows.Next() {
		l, err := scanLane(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *DB) Lane(ctx context.Context, id int64) (store.Lane, error) {
	cond, args := s.in("lanes")
	l, err := scanLane(s.db.QueryRowContext(ctx, `SELECT `+laneCols+` FROM lanes WHERE id = ?`+cond, append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return l, store.ErrNotFound
	}
	return l, err
}

func (s *DB) CreateLane(ctx context.Context, l store.Lane) (store.Lane, error) {
	scope, err := json.Marshal(nonNil(l.Scope))
	if err != nil {
		return l, err
	}
	if err := s.mustOwn(ctx, s.db, "repos", "id", l.RepoID); err != nil {
		return l, err
	}
	if err := s.mustOwnRefs(ctx, s.db, "lanes", map[string]int64{"origin_run": l.Origin.Run}); err != nil {
		return l, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO lanes (repo_id, name, branch, base, worktree, scope, state, created,
			origin_via, origin_agent, origin_session, origin_run, origin_pid, origin_dir, origin_detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.RepoID, l.Name, l.Branch, l.Base, l.Worktree, string(scope), l.State, now(),
		l.Origin.Via, l.Origin.Agent, l.Origin.Session, l.Origin.Run, l.Origin.PID, l.Origin.Dir, l.Origin.Detail)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return l, fmt.Errorf("%w: a lane named %q or at %s is already open", store.ErrConflict, l.Name, l.Worktree)
		}
		return l, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return l, err
	}
	return s.Lane(ctx, id)
}

func (s *DB) SetLaneState(ctx context.Context, id int64, state string) error {
	closed := ""
	if state == store.LaneClosed {
		closed = now()
	}
	cond, args := s.in("lanes")
	res, err := s.db.ExecContext(ctx, `UPDATE lanes SET state = ?, closed = ? WHERE id = ?`+cond, append([]any{state, closed, id}, args...)...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (s *DB) SetLaneScope(ctx context.Context, id int64, scope []string) error {
	b, err := json.Marshal(nonNil(scope))
	if err != nil {
		return err
	}
	cond, args := s.in("lanes")
	_, err = s.db.ExecContext(ctx, `UPDATE lanes SET scope = ? WHERE id = ?`+cond, append([]any{string(b), id}, args...)...)
	return err
}

func (s *DB) DeleteLane(ctx context.Context, id int64) error {
	cond, args := s.in("lanes")
	_, err := s.db.ExecContext(ctx, `DELETE FROM lanes WHERE id = ?`+cond, append([]any{id}, args...)...)
	return err
}

func (s *DB) Repo(ctx context.Context, id int64) (store.Repo, error) {
	cond, args := s.in("repos")
	r, err := scanRepo(s.db.QueryRowContext(ctx, `SELECT `+repoCols+` FROM repos WHERE id = ?`+cond, append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return r, store.ErrNotFound
	}
	return r, err
}

const runCols = `id, lane_id, agent, model, prompt, state, pid, log, start_sha, end_sha, commits, outside, exit_code, error, started, ended, session, parent, cost_usd, credits, session_usd, session_credits, dismissed, cost_estimated, reason, started_by`

func scanRun(sc interface{ Scan(...any) error }) (store.Run, error) {
	var r store.Run
	var outside, started, ended, dismissed string
	var exit sql.NullInt64
	if err := sc.Scan(&r.ID, &r.LaneID, &r.Agent, &r.Model, &r.Prompt, &r.State, &r.PID, &r.Log,
		&r.StartSHA, &r.EndSHA, &r.Commits, &outside, &exit, &r.Error, &started, &ended, &r.Session, &r.Parent, &r.CostUSD, &r.Credits, &r.SessionUSD, &r.SessionCredits, &dismissed, &r.CostEstimated, &r.Reason, &r.StartedBy); err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(outside), &r.Outside); err != nil {
		return r, err
	}
	if exit.Valid {
		code := int(exit.Int64)
		r.ExitCode = &code
	}
	r.Started = parseTime(started)
	if ended != "" {
		t := parseTime(ended)
		r.Ended = &t
	}
	if dismissed != "" {
		t := parseTime(dismissed)
		r.Dismissed = &t
	}
	return r, nil
}

func (s *DB) CreateRun(ctx context.Context, r store.Run) (store.Run, error) {
	if err := s.mustOwn(ctx, s.db, "lanes", "id", r.LaneID); err != nil {
		return r, err
	}
	if err := s.mustOwnRefs(ctx, s.db, "runs", map[string]int64{"parent": r.Parent}); err != nil {
		return r, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO runs (lane_id, agent, model, prompt, state, log, start_sha, started, session, parent, started_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.LaneID, r.Agent, r.Model, r.Prompt, r.State, r.Log, r.StartSHA, now(), r.Session, r.Parent, r.StartedBy)
	if err != nil {
		return r, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return r, err
	}
	return s.Run(ctx, id)
}

// UpdateRun writes a run's mutable fields: state, pid, end, commits, outcome.
func (s *DB) UpdateRun(ctx context.Context, r store.Run) error {
	outside, err := json.Marshal(nonNil(r.Outside))
	if err != nil {
		return err
	}
	var exit any
	if r.ExitCode != nil {
		exit = *r.ExitCode
	}
	ended := ""
	if r.Ended != nil {
		ended = r.Ended.UTC().Format(time.RFC3339Nano)
	}
	cond, args := s.in("runs")
	_, err = s.db.ExecContext(ctx, `
		UPDATE runs SET state = ?, pid = ?, log = ?, end_sha = ?, commits = ?, outside = ?,
			exit_code = ?, error = ?, ended = ?, session = ?, cost_usd = ?, credits = ?,
			session_usd = ?, session_credits = ?, cost_estimated = ?, reason = ? WHERE id = ?`+cond,
		append([]any{r.State, r.PID, r.Log, r.EndSHA, r.Commits, string(outside), exit, r.Error, ended, r.Session, r.CostUSD, r.Credits,
			r.SessionUSD, r.SessionCredits, r.CostEstimated, r.Reason, r.ID}, args...)...)
	return err
}

// DismissRun marks a run dismissed at the given time, or with nil clears the mark. It
// touches nothing else of the run. Only a run that ended without succeeding can be
// dismissed: ErrNotFound for no such run, ErrConflict for one that is running or
// succeeded.
func (s *DB) DismissRun(ctx context.Context, id int64, at *time.Time) error {
	r, err := s.Run(ctx, id)
	if err != nil {
		return err
	}
	val := ""
	if at != nil {
		if !store.Dismissable(r.State) {
			return fmt.Errorf("run %d is %s, so it is not on the board to dismiss: %w", id, r.State, store.ErrConflict)
		}
		val = at.UTC().Format(time.RFC3339Nano)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE runs SET dismissed = ? WHERE id = ?`, val, id)
	return err
}

func (s *DB) Run(ctx context.Context, id int64) (store.Run, error) {
	cond, args := s.in("runs")
	r, err := scanRun(s.db.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`+cond, append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return r, store.ErrNotFound
	}
	return r, err
}

// Runs returns the newest runs first; laneID 0 means every lane, state "" every state.
func (s *DB) Runs(ctx context.Context, laneID int64, state string, limit int) ([]store.Run, error) {
	cond, args := s.in("runs")
	q := `SELECT ` + runCols + ` FROM runs WHERE (? = 0 OR lane_id = ?) AND (? = '' OR state = ?)` + cond + ` ORDER BY id DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, q, append(append([]any{laneID, laneID, state, state}, args...), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *DB) AddEvent(ctx context.Context, e store.Event) (store.Event, error) {
	if err := s.mustOwn(ctx, s.db, "runs", "id", e.RunID); err != nil {
		return e, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO events (run_id, kind, status, text, created) VALUES (?, ?, ?, ?, ?)`,
		e.RunID, e.Kind, e.Status, e.Text, now())
	if err != nil {
		return e, err
	}
	e.ID, _ = res.LastInsertId()
	return e, nil
}

func (s *DB) Events(ctx context.Context, runID int64) ([]store.Event, error) {
	cond, args := s.in("events")
	rows, err := s.db.QueryContext(ctx, `SELECT id, run_id, kind, status, text, created FROM events WHERE run_id = ?`+cond+` ORDER BY id`, append([]any{runID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Event
	for rows.Next() {
		var e store.Event
		var created string
		if err := rows.Scan(&e.ID, &e.RunID, &e.Kind, &e.Status, &e.Text, &created); err != nil {
			return nil, err
		}
		e.Created = parseTime(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

const decisionCols = `id, run_id, question, options, recommendation, why, state, answer, answer_run, created, answered`

func scanDecision(sc interface{ Scan(...any) error }) (store.Decision, error) {
	var d store.Decision
	var options, created, answered string
	if err := sc.Scan(&d.ID, &d.RunID, &d.Question, &options, &d.Recommendation, &d.Why, &d.State, &d.Answer, &d.AnswerRun, &created, &answered); err != nil {
		return d, err
	}
	if err := json.Unmarshal([]byte(options), &d.Options); err != nil {
		return d, err
	}
	d.Created = parseTime(created)
	if answered != "" {
		t := parseTime(answered)
		d.Answered = &t
	}
	return d, nil
}

func (s *DB) CreateDecision(ctx context.Context, d store.Decision) (store.Decision, error) {
	options, err := json.Marshal(nonNil(d.Options))
	if err != nil {
		return d, err
	}
	if err := s.mustOwn(ctx, s.db, "runs", "id", d.RunID); err != nil {
		return d, err
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO decisions (run_id, question, options, recommendation, why, state, created)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		d.RunID, d.Question, string(options), d.Recommendation, d.Why, store.DecisionOpen, now())
	if err != nil {
		return d, err
	}
	id, _ := res.LastInsertId()
	return s.Decision(ctx, id)
}

func (s *DB) Decision(ctx context.Context, id int64) (store.Decision, error) {
	cond, args := s.in("decisions")
	d, err := scanDecision(s.db.QueryRowContext(ctx, `SELECT `+decisionCols+` FROM decisions WHERE id = ?`+cond, append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return d, store.ErrNotFound
	}
	return d, err
}

// Decisions returns decisions in a state ("" for all), oldest first.
func (s *DB) Decisions(ctx context.Context, state string) ([]store.Decision, error) {
	cond, args := s.in("decisions")
	rows, err := s.db.QueryContext(ctx, `SELECT `+decisionCols+` FROM decisions WHERE (? = '' OR state = ?)`+cond+` ORDER BY id`, append([]any{state, state}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Decision
	for rows.Next() {
		d, err := scanDecision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *DB) SetDecisionState(ctx context.Context, id int64, state string) (store.Decision, error) {
	cond, args := s.in("decisions")
	res, err := s.db.ExecContext(ctx, `UPDATE decisions SET state = ? WHERE id = ?`+cond, append([]any{state, id}, args...)...)
	if err != nil {
		return store.Decision{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.Decision{}, store.ErrNotFound
	}
	return s.Decision(ctx, id)
}

// AnswerDecision records an answer to an open decision; ErrConflict if it is not open.
func (s *DB) AnswerDecision(ctx context.Context, id int64, answer string) (store.Decision, error) {
	cond, args := s.in("decisions")
	res, err := s.db.ExecContext(ctx, `UPDATE decisions SET state = ?, answer = ?, answered = ? WHERE id = ? AND state = ?`+cond,
		append([]any{store.DecisionAnswered, answer, now(), id, store.DecisionOpen}, args...)...)
	if err != nil {
		return store.Decision{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Decision(ctx, id); err != nil {
			return store.Decision{}, err
		}
		return store.Decision{}, fmt.Errorf("%w: decision %d is not open", store.ErrConflict, id)
	}
	return s.Decision(ctx, id)
}

func (s *DB) SetDecisionRun(ctx context.Context, id, runID int64) error {
	if err := s.mustOwnRefs(ctx, s.db, "decisions", map[string]int64{"answer_run": runID}); err != nil {
		return err
	}
	cond, args := s.in("decisions")
	_, err := s.db.ExecContext(ctx, `UPDATE decisions SET answer_run = ? WHERE id = ?`+cond, append([]any{runID, id}, args...)...)
	return err
}

const requestCols = `id, from_run, kind, lane, message, state, agent, target_run, reply, reply_run, depth, note, created, updated,
	COALESCE(to_group, ''), COALESCE(from_group, ''), COALESCE(evidence, ''), COALESCE(touches, ''), COALESCE(version, '')`

// nullList stores a list as JSON, or NULL when it is empty.
func nullList(l []string) any {
	if len(l) == 0 {
		return nil
	}
	b, _ := json.Marshal(l)
	return string(b)
}

// nullText stores "" as NULL, so a request not addressed to a group has no group.
func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func listOf(s string) []string {
	var l []string
	if s != "" {
		json.Unmarshal([]byte(s), &l)
	}
	return l
}

func scanRequest(sc interface{ Scan(...any) error }) (store.Request, error) {
	var q store.Request
	var created, updated, evidence, touches string
	err := sc.Scan(&q.ID, &q.FromRun, &q.Kind, &q.Lane, &q.Message, &q.State, &q.Agent, &q.TargetRun,
		&q.Reply, &q.ReplyRun, &q.Depth, &q.Note, &created, &updated,
		&q.Group, &q.FromGroup, &evidence, &touches, &q.Version)
	q.Created, q.Updated = parseTime(created), parseTime(updated)
	q.Evidence, q.Touches = listOf(evidence), listOf(touches)
	return q, err
}

func (s *DB) CreateRequest(ctx context.Context, q store.Request) (store.Request, error) {
	if err := s.mustOwn(ctx, s.db, "runs", "id", q.FromRun); err != nil {
		return q, err
	}
	t := now()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO requests (from_run, kind, lane, message, state, agent, depth, note, created, updated,
			to_group, from_group, evidence, touches, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		q.FromRun, q.Kind, q.Lane, q.Message, q.State, q.Agent, q.Depth, q.Note, t, t,
		nullText(q.Group), nullText(q.FromGroup), nullList(q.Evidence), nullList(q.Touches), nullText(q.Version))
	if err != nil {
		return q, err
	}
	id, _ := res.LastInsertId()
	return s.Request(ctx, id)
}

func (s *DB) UpdateRequest(ctx context.Context, q store.Request) error {
	if err := s.mustOwnRefs(ctx, s.db, "requests", map[string]int64{"target_run": q.TargetRun, "reply_run": q.ReplyRun}); err != nil {
		return err
	}
	cond, args := s.in("requests")
	_, err := s.db.ExecContext(ctx, `
		UPDATE requests SET lane = ?, state = ?, agent = ?, target_run = ?, reply = ?, reply_run = ?, note = ?, updated = ?
		WHERE id = ?`+cond,
		append([]any{q.Lane, q.State, q.Agent, q.TargetRun, q.Reply, q.ReplyRun, q.Note, now(), q.ID}, args...)...)
	return err
}

func (s *DB) Request(ctx context.Context, id int64) (store.Request, error) {
	cond, args := s.in("requests")
	q, err := scanRequest(s.db.QueryRowContext(ctx, `SELECT `+requestCols+` FROM requests WHERE id = ?`+cond, append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return q, store.ErrNotFound
	}
	return q, err
}

// Requests returns requests in any of the states (all when none), oldest first.
func (s *DB) Requests(ctx context.Context, states ...string) ([]store.Request, error) {
	cond, args := s.in("requests")
	rows, err := s.db.QueryContext(ctx, `SELECT `+requestCols+` FROM requests WHERE 1 = 1`+cond+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	want := map[string]bool{}
	for _, st := range states {
		want[st] = true
	}
	var out []store.Request
	for rows.Next() {
		q, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		if len(want) == 0 || want[q.State] {
			out = append(out, q)
		}
	}
	return out, rows.Err()
}

func (s *DB) AddFeed(ctx context.Context, kind, text string, ref int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO feed (kind, text, ref, created, tenant_id) VALUES (?, ?, ?, ?, ?)`, kind, text, ref, now(), s.newRowTenant())
	return err
}

// Feed returns items after an id, oldest first.
func (s *DB) Feed(ctx context.Context, after int64, limit int) ([]store.FeedItem, error) {
	cond, args := s.in("feed")
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, text, ref, created FROM feed WHERE id > ?`+cond+` ORDER BY id LIMIT ?`, append(append([]any{after}, args...), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.FeedItem
	for rows.Next() {
		var f store.FeedItem
		var created string
		if err := rows.Scan(&f.ID, &f.Kind, &f.Text, &f.Ref, &created); err != nil {
			return nil, err
		}
		f.Created = parseTime(created)
		out = append(out, f)
	}
	return out, rows.Err()
}

// LastFeed is the newest feed id, 0 when there is none.
func (s *DB) LastFeed(ctx context.Context) (int64, error) {
	var id sql.NullInt64
	cond, args := s.in("feed")
	err := s.db.QueryRowContext(ctx, `SELECT MAX(id) FROM feed WHERE 1 = 1`+cond, args...).Scan(&id)
	return id.Int64, err
}

func (s *DB) Setting(ctx context.Context, key string) (string, error) {
	var v string
	cond, args := s.in("settings")
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`+cond, append([]any{key}, args...)...).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *DB) SetSetting(ctx context.Context, key, value string) error {
	if s.tenant == 0 {
		_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
		return err
	}
	// The key is still unique across tenants (a shared key, see tableTenancy): another
	// tenant's row with this key is a conflict, never overwritten.
	res, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value, tenant_id) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value WHERE settings.tenant_id = excluded.tenant_id`, key, value, s.tenant)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: setting %q belongs to another team", store.ErrConflict, key)
	}
	return nil
}

func (s *DB) LaneForge(ctx context.Context, laneID int64) (store.LaneForge, error) {
	f := store.LaneForge{LaneID: laneID}
	var created, updated, started, finished string
	cond, args := s.in("lane_forge")
	err := s.db.QueryRowContext(ctx, `SELECT mr, mr_state, mr_url, pipeline, pipeline_status, fix_tries, gate_tries, merge_sha,
		mr_created, mr_updated, pipeline_started, pipeline_finished, approved, require_approval, threads_seen, owner_blocking
		FROM lane_forge WHERE lane_id = ?`+cond, append([]any{laneID}, args...)...).
		Scan(&f.MR, &f.MRState, &f.MRURL, &f.Pipeline, &f.PipelineStatus, &f.FixTries, &f.GateTries, &f.MergeSHA,
			&created, &updated, &started, &finished, &f.Approved, &f.RequireApproval, &f.ThreadsSeen, &f.OwnerBlocking)
	if errors.Is(err, sql.ErrNoRows) {
		return f, nil
	}
	f.MRCreated, f.MRUpdated = parseTime(created), parseTime(updated)
	f.PipelineStarted, f.PipelineFinished = parseTime(started), parseTime(finished)
	return f, err
}

// timeText is a time as stored: UTC, or ” for the zero time.
func timeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (s *DB) PutLaneForge(ctx context.Context, f store.LaneForge) error {
	if err := s.mustOwn(ctx, s.db, "lanes", "id", f.LaneID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO lane_forge (lane_id, mr, mr_state, mr_url, pipeline, pipeline_status, fix_tries, gate_tries, merge_sha,
			mr_created, mr_updated, pipeline_started, pipeline_finished, approved, require_approval, threads_seen, owner_blocking, updated)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (lane_id) DO UPDATE SET mr = excluded.mr, mr_state = excluded.mr_state, mr_url = excluded.mr_url,
			pipeline = excluded.pipeline, pipeline_status = excluded.pipeline_status, fix_tries = excluded.fix_tries,
			gate_tries = excluded.gate_tries, merge_sha = excluded.merge_sha,
			mr_created = excluded.mr_created, mr_updated = excluded.mr_updated,
			pipeline_started = excluded.pipeline_started, pipeline_finished = excluded.pipeline_finished,
			approved = excluded.approved, require_approval = excluded.require_approval, threads_seen = excluded.threads_seen, owner_blocking = excluded.owner_blocking,
			updated = excluded.updated`,
		f.LaneID, f.MR, f.MRState, f.MRURL, f.Pipeline, f.PipelineStatus, f.FixTries, f.GateTries, f.MergeSHA,
		timeText(f.MRCreated), timeText(f.MRUpdated), timeText(f.PipelineStarted), timeText(f.PipelineFinished), f.Approved, f.RequireApproval, f.ThreadsSeen, f.OwnerBlocking, now())
	return err
}

func (s *DB) AddSpend(ctx context.Context, sp store.Spend) error {
	if err := s.mustOwnRefs(ctx, s.db, "spend", map[string]int64{"ref": sp.Ref}); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO spend (day, source, ref, usd, credits, created, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		sp.Day, sp.Source, sp.Ref, sp.USD, sp.Credits, now(), s.newRowTenant())
	return err
}

// SpendOn totals a day's spend by source.
func (s *DB) SpendOn(ctx context.Context, day string) (map[string]store.Spend, error) {
	cond, args := s.in("spend")
	rows, err := s.db.QueryContext(ctx, `SELECT source, SUM(usd), SUM(credits), COUNT(*) FROM spend WHERE day = ?`+cond+` GROUP BY source`, append([]any{day}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]store.Spend{}
	for rows.Next() {
		var sp store.Spend
		if err := rows.Scan(&sp.Source, &sp.USD, &sp.Credits, &sp.Ref); err != nil {
			return nil, err
		}
		sp.Day = day
		out[sp.Source] = sp
	}
	return out, rows.Err()
}

func (s *DB) CreateReservation(ctx context.Context, r store.Reservation) (store.Reservation, error) {
	if err := s.mustOwn(ctx, s.db, "repos", "id", r.RepoID); err != nil {
		return r, err
	}
	if err := s.mustOwnRefs(ctx, s.db, "reservations", map[string]int64{"lane_id": r.LaneID}); err != nil {
		return r, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO reservations (repo_id, lane_id, tag, state, created) VALUES (?, ?, ?, ?, ?)`,
		r.RepoID, r.LaneID, r.Tag, r.State, now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return r, fmt.Errorf("%w: %s is already reserved", store.ErrConflict, r.Tag)
		}
		return r, err
	}
	r.ID, _ = res.LastInsertId()
	return r, nil
}

// Reservations returns a repo's live reservations (not released), oldest first.
func (s *DB) Reservations(ctx context.Context, repoID int64) ([]store.Reservation, error) {
	cond, args := s.in("reservations")
	rows, err := s.db.QueryContext(ctx, `SELECT id, repo_id, lane_id, tag, state, sha, created FROM reservations
		WHERE repo_id = ? AND state != ?`+cond+` ORDER BY id`, append([]any{repoID, store.TagReleased}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Reservation
	for rows.Next() {
		var r store.Reservation
		var created string
		if err := rows.Scan(&r.ID, &r.RepoID, &r.LaneID, &r.Tag, &r.State, &r.SHA, &created); err != nil {
			return nil, err
		}
		r.Created = parseTime(created)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *DB) SetReservation(ctx context.Context, id int64, state, sha string) error {
	cond, args := s.in("reservations")
	_, err := s.db.ExecContext(ctx, `UPDATE reservations SET state = ?, sha = CASE WHEN ? = '' THEN sha ELSE ? END WHERE id = ?`+cond, append([]any{state, sha, sha, id}, args...)...)
	return err
}

// PutConversation adds an adopted conversation, or refreshes what is known about it.
func (s *DB) PutConversation(ctx context.Context, c store.Conversation) error {
	if err := s.mustOwnRefs(ctx, s.db, "conversations", map[string]int64{"repo_id": c.RepoID}); err != nil {
		return err
	}
	b, _ := json.Marshal(nonNil(c.Branches))
	// A conversation's id is the agent's session id, unique across tenants: another
	// tenant's conversation with this id is a conflict, never overwritten.
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO conversations (id, agent, repo_id, dir, title, branches, file, started, last, imported, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET repo_id = excluded.repo_id, dir = excluded.dir, title = excluded.title,
			branches = excluded.branches, file = excluded.file, started = excluded.started, last = excluded.last
			WHERE ? = 0 OR conversations.tenant_id = excluded.tenant_id`,
		c.ID, c.Agent, c.RepoID, c.Dir, c.Title, string(b), c.File,
		c.Started.UTC().Format(time.RFC3339Nano), c.Last.UTC().Format(time.RFC3339Nano), now(), s.newRowTenant(), s.tenant)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 && s.tenant != 0 {
		return fmt.Errorf("%w: conversation %s belongs to another team", store.ErrConflict, c.ID)
	}
	return nil
}

// Conversations returns adopted conversations, most recent first; repoID 0 for all.
func (s *DB) Conversations(ctx context.Context, repoID int64) ([]store.Conversation, error) {
	cond, args := s.in("conversations")
	rows, err := s.db.QueryContext(ctx, `SELECT id, agent, repo_id, dir, title, branches, file, started, last
		FROM conversations WHERE (? = 0 OR repo_id = ?)`+cond+` ORDER BY last DESC`, append([]any{repoID, repoID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Conversation
	for rows.Next() {
		var c store.Conversation
		var branches, started, last string
		if err := rows.Scan(&c.ID, &c.Agent, &c.RepoID, &c.Dir, &c.Title, &branches, &c.File, &started, &last); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(branches), &c.Branches)
		c.Started, c.Last = parseTime(started), parseTime(last)
		out = append(out, c)
	}
	return out, rows.Err()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *DB) AddDeskEvent(ctx context.Context, e store.DeskEvent) (store.DeskEvent, error) {
	if err := s.mustOwn(ctx, s.db, "workspaces", "id", e.WorkspaceID); err != nil {
		return e, err
	}
	return addDeskEvent(ctx, s.db, e)
}

func addDeskEvent(ctx context.Context, db execer, e store.DeskEvent) (store.DeskEvent, error) {
	e.Created = time.Now().UTC()
	labels := ""
	if !e.Labels.Empty() {
		b, err := json.Marshal(e.Labels)
		if err != nil {
			return e, err
		}
		labels = string(b)
	}
	res, err := db.ExecContext(ctx, `INSERT INTO desk_events (workspace_id, kind, text, turn, origin, created, labels) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.WorkspaceID, e.Kind, e.Text, e.Turn, e.Origin, e.Created.Format(time.RFC3339Nano), labels)
	if err != nil {
		return e, err
	}
	if e.Seq, err = res.LastInsertId(); err != nil {
		return e, err
	}
	// A message that starts a turn is its own turn's id.
	if e.Turn == 0 && (e.Kind == store.DeskUser || e.Kind == store.DeskSystem) {
		if _, err := db.ExecContext(ctx, `UPDATE desk_events SET turn = seq WHERE seq = ?`, e.Seq); err != nil {
			return e, err
		}
		e.Turn = e.Seq
	}
	return e, nil
}

func (s *DB) DeskEvents(ctx context.Context, workspaceID, after int64, limit int) ([]store.DeskEvent, error) {
	cond, args := s.in("desk_events")
	return s.deskEvents(ctx, `SELECT seq, workspace_id, kind, text, turn, origin, created, labels FROM desk_events
		WHERE workspace_id = ? AND seq > ?`+cond+` ORDER BY seq LIMIT ?`, append(append([]any{workspaceID, after}, args...), limit)...)
}

func (s *DB) DeskHistory(ctx context.Context, workspaceID, before int64, limit int) ([]store.DeskEvent, error) {
	if before <= 0 {
		before = math.MaxInt64
	}
	cond, args := s.in("desk_events")
	out, err := s.deskEvents(ctx, `SELECT seq, workspace_id, kind, text, turn, origin, created, labels FROM desk_events
		WHERE workspace_id = ? AND seq < ?`+cond+` ORDER BY seq DESC LIMIT ?`, append(append([]any{workspaceID, before}, args...), limit)...)
	slices.Reverse(out)
	return out, err
}

func (s *DB) deskEvents(ctx context.Context, q string, args ...any) ([]store.DeskEvent, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.DeskEvent
	for rows.Next() {
		var e store.DeskEvent
		var created, labels string
		if err := rows.Scan(&e.Seq, &e.WorkspaceID, &e.Kind, &e.Text, &e.Turn, &e.Origin, &created, &labels); err != nil {
			return nil, err
		}
		if labels != "" {
			var l store.TurnLabels
			if json.Unmarshal([]byte(labels), &l) == nil && !l.Empty() {
				e.Labels = &l
			}
		}
		e.Created = parseTime(created)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return out, s.fillAttachments(ctx, out)
}

func (s *DB) TrimDeskEvents(ctx context.Context, workspaceID int64, keep int) error {
	if err := s.mustOwn(ctx, s.db, "workspaces", "id", workspaceID); errors.Is(err, store.ErrNotFound) {
		return nil // another tenant's workspace trims as a missing one does: nothing
	} else if err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM desk_events WHERE workspace_id = ? AND seq <= (
		SELECT seq FROM desk_events WHERE workspace_id = ? ORDER BY seq DESC LIMIT 1 OFFSET ?)`, workspaceID, workspaceID, keep)
	return err
}
