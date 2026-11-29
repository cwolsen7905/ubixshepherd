package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

// Workers is the store's view as a store.WorkerStore. The tables keep their first names,
// cluster_members and member_credentials.
func (s *DB) Workers() store.WorkerStore { return workerStore{s} }

type workerStore struct{ s *DB }

var _ store.WorkerStore = workerStore{}

func (m workerStore) AddWorker(ctx context.Context, name, codeHash string, until time.Time) error {
	tx, err := m.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_credentials WHERE member = ?`, name).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return store.ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cluster_members (name, code_hash, code_until, created) VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET code_hash = excluded.code_hash, code_until = excluded.code_until`,
		name, codeHash, tstr(until), tstr(time.Now())); err != nil {
		return err
	}
	return tx.Commit()
}

func (m workerStore) Workers(ctx context.Context) ([]store.Worker, error) {
	rows, err := m.s.db.QueryContext(ctx, `SELECT name, daemon_id, pending_id, code_hash, code_until, version, api_level,
		capabilities, created, last_seen, EXISTS (SELECT 1 FROM member_credentials c WHERE c.member = cluster_members.name), owner
		FROM cluster_members ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Worker
	for rows.Next() {
		var mb store.Worker
		var code, until, caps, created, seen string
		if err := rows.Scan(&mb.Name, &mb.DaemonID, &mb.PendingID, &code, &until, &mb.Version, &mb.APILevel, &caps, &created, &seen, &mb.Enrolled, &mb.Owner); err != nil {
			return nil, err
		}
		if code != "" {
			mb.CodeUntil = parseTime(until)
		}
		json.Unmarshal([]byte(caps), &mb.Capabilities)
		mb.Created, mb.LastSeen = parseTime(created), parseTime(seen)
		out = append(out, mb)
	}
	return out, rows.Err()
}

func (m workerStore) Enrol(ctx context.Context, codeHash, daemonID, credID, credHash string, now time.Time) (string, error) {
	tx, err := m.s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var name string
	// Clearing the hash is what spends the code, so two enrolments with one code cannot
	// both find it.
	err = tx.QueryRowContext(ctx, `UPDATE cluster_members SET code_hash = '', code_until = '', daemon_id = ?, pending_id = ''
		WHERE code_hash = ? AND code_hash != '' AND code_until > ? RETURNING name`, daemonID, codeHash, tstr(now)).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO member_credentials (id, member, hash, created) VALUES (?, ?, ?, ?)`,
		credID, name, credHash, tstr(now)); err != nil {
		return "", err
	}
	return name, tx.Commit()
}

func (m workerStore) CredentialWorker(ctx context.Context, credHash string) (string, error) {
	var name string
	err := m.s.db.QueryRowContext(ctx, `SELECT member FROM member_credentials WHERE hash = ?`, credHash).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.ErrNotFound
	}
	return name, err
}

func (m workerStore) Handshake(ctx context.Context, name, version string, apiLevel int, caps []string, seen time.Time) error {
	if caps == nil {
		caps = []string{}
	}
	b, _ := json.Marshal(caps)
	return m.exec(ctx, `UPDATE cluster_members SET version = ?, api_level = ?, capabilities = ?, last_seen = ? WHERE name = ?`,
		version, apiLevel, string(b), tstr(seen), name)
}

func (m workerStore) Seen(ctx context.Context, name string, seen time.Time) error {
	return m.exec(ctx, `UPDATE cluster_members SET last_seen = ? WHERE name = ?`, tstr(seen), name)
}

func (m workerStore) SetPendingID(ctx context.Context, name, id string) error {
	return m.exec(ctx, `UPDATE cluster_members SET pending_id = ? WHERE name = ?`, id, name)
}

func (m workerStore) ConfirmID(ctx context.Context, name string) error {
	return m.exec(ctx, `UPDATE cluster_members SET daemon_id = pending_id, pending_id = '' WHERE name = ? AND pending_id != ''`, name)
}

func (m workerStore) RevokeWorker(ctx context.Context, name string) error {
	if _, err := m.s.db.ExecContext(ctx, `DELETE FROM member_credentials WHERE member = ?`, name); err != nil {
		return err
	}
	return m.exec(ctx, `UPDATE cluster_members SET daemon_id = '', pending_id = '' WHERE name = ?`, name)
}

func (m workerStore) RemoveWorker(ctx context.Context, name string) error {
	if err := m.exec(ctx, `DELETE FROM cluster_members WHERE name = ?`, name); err != nil {
		return err
	}
	// What it filed stays in the tenant's feed; its cursor and lanes go with it.
	for _, q := range []string{`DELETE FROM worker_feed WHERE worker = ?`, `DELETE FROM worker_lanes WHERE worker = ?`} {
		if _, err := m.s.db.ExecContext(ctx, q, name); err != nil {
			return err
		}
	}
	return nil
}

// exec runs a write that must touch one worker.
func (m workerStore) exec(ctx context.Context, q string, args ...any) error {
	res, err := m.s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (m workerStore) SetOwner(ctx context.Context, name string, user int64) error {
	res, err := m.s.db.ExecContext(ctx, `UPDATE cluster_members SET owner = ? WHERE name = ?`, user, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (m workerStore) FileWorkerFeed(ctx context.Context, worker, source string, tenant int64, items []store.WorkerFeedItem) (int, error) {
	tx, err := m.s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	for _, it := range items {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO worker_feed (worker, source, seq, tenant_id, filed) VALUES (?, ?, ?, ?, ?)`, worker, source, it.Seq, tenant, now())
		if err != nil {
			return 0, err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			continue
		}
		created := it.Created
		if created.IsZero() {
			created = time.Now()
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO feed (kind, text, ref, created, tenant_id) VALUES (?, ?, 0, ?, ?)`, it.Kind, it.Text, tstr(created), tenant); err != nil {
			return 0, err
		}
		n++
	}
	return n, tx.Commit()
}

func (m workerStore) WorkerFeedAfter(ctx context.Context, worker, source string) (int64, bool, error) {
	var seq sql.NullInt64
	var any int
	err := m.s.db.QueryRowContext(ctx, `SELECT (SELECT MAX(seq) FROM worker_feed WHERE worker = ? AND source = ?),
		EXISTS (SELECT 1 FROM worker_feed WHERE worker = ?)`, worker, source, worker).Scan(&seq, &any)
	return seq.Int64, any == 1, err
}

func (m workerStore) PutWorkerLanes(ctx context.Context, worker string, tenant int64, lanes []store.WorkerLane) error {
	tx, err := m.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM worker_lanes WHERE worker = ?`, worker); err != nil {
		return err
	}
	for _, l := range lanes {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO worker_lanes (worker, lane, name, origin, tenant_id, updated) VALUES (?, ?, ?, ?, ?, ?)`,
			worker, l.ID, l.Name, l.Origin, tenant, now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (m workerStore) AddWorkerLane(ctx context.Context, worker string, tenant int64, l store.WorkerLane) error {
	_, err := m.s.db.ExecContext(ctx, `INSERT INTO worker_lanes (worker, lane, name, origin, tenant_id, updated) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (worker, lane) DO UPDATE SET name = excluded.name, tenant_id = excluded.tenant_id, updated = excluded.updated,
		origin = CASE WHEN excluded.origin != '' THEN excluded.origin ELSE worker_lanes.origin END`,
		worker, l.ID, l.Name, l.Origin, tenant, now())
	return err
}

func (m workerStore) WorkerLanes(ctx context.Context, tenant int64) ([]store.WorkerLane, error) {
	rows, err := m.s.db.QueryContext(ctx, `SELECT worker, lane, name, origin FROM worker_lanes WHERE tenant_id = ? ORDER BY worker, lane`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.WorkerLane
	for rows.Next() {
		var l store.WorkerLane
		if err := rows.Scan(&l.Worker, &l.ID, &l.Name, &l.Origin); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
