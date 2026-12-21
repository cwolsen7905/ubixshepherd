package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

const briefCols = `id, group_name, text, state, drafted_by, COALESCE(approved_by, ''), created, COALESCE(approved_at, '')`

func scanBrief(sc interface{ Scan(...any) error }) (store.GroupBrief, error) {
	var b store.GroupBrief
	var created, approved string
	err := sc.Scan(&b.ID, &b.Group, &b.Text, &b.State, &b.DraftedBy, &b.ApprovedBy, &created, &approved)
	b.Created = parseTime(created)
	if approved != "" {
		t := parseTime(approved)
		b.Approved = &t
	}
	return b, err
}

func (s *DB) SaveBriefDraft(ctx context.Context, group, text, draftedBy string) (store.GroupBrief, error) {
	if group == "" || strings.TrimSpace(text) == "" || draftedBy == "" {
		return store.GroupBrief{}, errors.New("a brief needs a group, text and a drafter")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.GroupBrief{}, err
	}
	defer tx.Rollback()
	cond, args := s.in("group_briefs")
	if _, err := tx.ExecContext(ctx, `UPDATE group_briefs SET state = ? WHERE group_name = ? AND state = ?`+cond,
		append([]any{store.BriefSuperseded, group, store.BriefDraft}, args...)...); err != nil {
		return store.GroupBrief{}, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO group_briefs (group_name, text, state, drafted_by, created, tenant_id) VALUES (?, ?, ?, ?, ?, ?)`,
		group, text, store.BriefDraft, draftedBy, now(), s.newRowTenant())
	if err != nil {
		// One draft per group is still across tenants (a shared key, see tableTenancy).
		if s.tenant != 0 && strings.Contains(err.Error(), "UNIQUE") {
			return store.GroupBrief{}, fmt.Errorf("%w: group %q has a draft brief in another team", store.ErrConflict, group)
		}
		return store.GroupBrief{}, err
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return store.GroupBrief{}, err
	}
	return s.GroupBrief(ctx, id)
}

func (s *DB) ApproveBrief(ctx context.Context, id int64, approvedBy string) (store.GroupBrief, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return store.GroupBrief{}, err
	}
	defer tx.Rollback()
	cond, cargs := s.in("group_briefs")
	b, err := scanBrief(tx.QueryRowContext(ctx, `SELECT `+briefCols+` FROM group_briefs WHERE id = ?`+cond, append([]any{id}, cargs...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return b, store.ErrNotFound
	}
	if err != nil {
		return b, err
	}
	if b.State != store.BriefDraft {
		return b, fmt.Errorf("%w: brief %d is %s, not a draft", store.ErrConflict, id, b.State)
	}
	if approvedBy == "" || approvedBy == b.DraftedBy {
		return b, store.ErrSelfApproval
	}
	t := now()
	if _, err := tx.ExecContext(ctx, `UPDATE group_briefs SET state = ? WHERE group_name = ? AND state = ?`+cond,
		append([]any{store.BriefSuperseded, b.Group, store.BriefApproved}, cargs...)...); err != nil {
		return b, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE group_briefs SET state = ?, approved_by = ?, approved_at = ? WHERE id = ?`,
		store.BriefApproved, approvedBy, t, id); err != nil {
		// One approved brief per group is still across tenants (a shared key).
		if s.tenant != 0 && strings.Contains(err.Error(), "UNIQUE") {
			return b, fmt.Errorf("%w: group %q has an approved brief in another team", store.ErrConflict, b.Group)
		}
		return b, err
	}
	if err := tx.Commit(); err != nil {
		return b, err
	}
	return s.GroupBrief(ctx, id)
}

func (s *DB) oneBrief(ctx context.Context, where string, args ...any) (store.GroupBrief, error) {
	cond, cargs := s.in("group_briefs")
	b, err := scanBrief(s.db.QueryRowContext(ctx, `SELECT `+briefCols+` FROM group_briefs WHERE `+where+cond+` ORDER BY id DESC LIMIT 1`, append(args, cargs...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return b, store.ErrNotFound
	}
	return b, err
}

func (s *DB) GroupBrief(ctx context.Context, id int64) (store.GroupBrief, error) {
	return s.oneBrief(ctx, `id = ?`, id)
}

func (s *DB) ApprovedBrief(ctx context.Context, group string) (store.GroupBrief, error) {
	return s.oneBrief(ctx, `group_name = ? AND state = ?`, group, store.BriefApproved)
}

func (s *DB) PendingBrief(ctx context.Context, group string) (store.GroupBrief, error) {
	return s.oneBrief(ctx, `group_name = ? AND state = ?`, group, store.BriefDraft)
}

func (s *DB) BriefHistory(ctx context.Context, group string) ([]store.GroupBrief, error) {
	cond, args := s.in("group_briefs")
	rows, err := s.db.QueryContext(ctx, `SELECT `+briefCols+` FROM group_briefs WHERE group_name = ?`+cond+` ORDER BY id DESC`, append([]any{group}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.GroupBrief
	for rows.Next() {
		b, err := scanBrief(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SpendRollup attributes a spend entry to a repo through its run (ref) and that run's
// lane. The desk's entries and entries with no run are not any repo's.
func (s *DB) SpendRollup(ctx context.Context, from, to string) (store.SpendRollup, error) {
	out := store.SpendRollup{From: from, To: to, Desk: store.Spend{Source: store.OriginDesk}, Other: store.Spend{Source: "other"}}
	spCond, spArgs := s.inAs("spend", "sp")
	// The run an entry names counts only when it is the tenant's too.
	runCond, runArgs := s.inAs("runs", "ru")
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.name, COUNT(*), SUM(sp.usd), SUM(sp.credits)
		FROM spend sp JOIN runs ru ON ru.id = sp.ref`+runCond+` JOIN lanes l ON l.id = ru.lane_id JOIN repos r ON r.id = l.repo_id
		WHERE sp.day >= ? AND sp.day <= ? AND sp.ref != 0 AND sp.source != ?`+spCond+`
		GROUP BY r.id ORDER BY r.name, r.id`, append(append(runArgs, from, to, store.OriginDesk), spArgs...)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var rs store.RepoSpend
		if err := rows.Scan(&rs.RepoID, &rs.Repo, &rs.Runs, &rs.USD, &rs.Credits); err != nil {
			return out, err
		}
		out.Repos = append(out.Repos, rs)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	// Everything else: the desk, and entries whose run is gone or never had one.
	rest, err := s.db.QueryContext(ctx, `
		SELECT sp.source = ?, COUNT(*), COALESCE(SUM(sp.usd), 0), COALESCE(SUM(sp.credits), 0)
		FROM spend sp
		WHERE sp.day >= ? AND sp.day <= ?
			AND (sp.source = ? OR sp.ref = 0 OR NOT EXISTS (SELECT 1 FROM runs ru JOIN lanes l ON l.id = ru.lane_id WHERE ru.id = sp.ref`+runCond+`))`+spCond+`
		GROUP BY sp.source = ?`, append(append(append([]any{store.OriginDesk, from, to, store.OriginDesk}, runArgs...), spArgs...), store.OriginDesk)...)
	if err != nil {
		return out, err
	}
	defer rest.Close()
	for rest.Next() {
		var desk bool
		var sp store.Spend
		if err := rest.Scan(&desk, &sp.Ref, &sp.USD, &sp.Credits); err != nil {
			return out, err
		}
		if desk {
			sp.Source = store.OriginDesk
			out.Desk = sp
		} else {
			sp.Source = "other"
			out.Other = sp
		}
	}
	return out, rest.Err()
}
