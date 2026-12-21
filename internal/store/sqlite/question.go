package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

const questionCols = `id, workspace_id, turn, topic_id, text, state, answered_turn, created, closed, repo, lane_id, next_id, options, recommendation, answer, auto`

func scanQuestion(sc interface{ Scan(...any) error }) (store.Question, error) {
	var q store.Question
	var created, closed, options string
	err := sc.Scan(&q.ID, &q.WorkspaceID, &q.Turn, &q.TopicID, &q.Text, &q.State, &q.AnsweredTurn, &created, &closed, &q.Repo, &q.LaneID, &q.NextID,
		&options, &q.Recommendation, &q.Answer, &q.Auto)
	if err != nil {
		return q, err
	}
	if err := json.Unmarshal([]byte(options), &q.Options); err != nil {
		return q, err
	}
	if len(q.Options) == 0 {
		q.Options = nil
	}
	q.Created = parseTime(created)
	if closed != "" {
		c := parseTime(closed)
		q.Closed = &c
	}
	return q, nil
}

func (s *DB) AddQuestion(ctx context.Context, q store.Question) (store.Question, error) {
	q.Text = strings.TrimSpace(q.Text)
	if q.Text == "" {
		return q, errors.New("a question needs text")
	}
	q.Text = cut(q.Text, store.MaxQuestionText)
	var opts []string
	for _, o := range q.Options {
		if o = strings.Join(strings.Fields(o), " "); o != "" && len(opts) < store.MaxQuestionOptions {
			opts = append(opts, cut(o, store.MaxQuestionOption))
		}
	}
	options, err := json.Marshal(nonNil(opts))
	if err != nil {
		return q, err
	}
	q.Recommendation = cut(strings.TrimSpace(q.Recommendation), store.MaxQuestionText)
	if err := s.mustOwn(ctx, s.db, "workspaces", "id", q.WorkspaceID); err != nil {
		return q, err
	}
	if err := s.mustOwnRefs(ctx, s.db, "desk_questions", map[string]int64{"topic_id": q.TopicID, "lane_id": q.LaneID, "next_id": q.NextID}); err != nil {
		return q, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO desk_questions (workspace_id, turn, topic_id, text, state, created, repo, lane_id, next_id, options, recommendation, auto)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, q.WorkspaceID, q.Turn, q.TopicID, q.Text, store.QuestionOpen, now(), q.Repo, q.LaneID, q.NextID,
		string(options), q.Recommendation, q.Auto)
	if err != nil {
		return q, err
	}
	id, _ := res.LastInsertId()
	return s.Question(ctx, id)
}

func (s *DB) Question(ctx context.Context, id int64) (store.Question, error) {
	cond, args := s.in("desk_questions")
	q, err := scanQuestion(s.db.QueryRowContext(ctx, `SELECT `+questionCols+` FROM desk_questions WHERE id = ?`+cond, append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return q, store.ErrNotFound
	}
	return q, err
}

func (s *DB) Questions(ctx context.Context, workspaceID int64, state string) ([]store.Question, error) {
	cond, args := s.in("desk_questions")
	rows, err := s.db.QueryContext(ctx, `SELECT `+questionCols+` FROM desk_questions
		WHERE (? = 0 OR workspace_id = ?) AND (? = '' OR state = ?)`+cond+` ORDER BY created, id`,
		append([]any{workspaceID, workspaceID, state, state}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []store.Question{}
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *DB) CloseQuestion(ctx context.Context, id int64, state string, answeredTurn int64, answer string) (store.Question, error) {
	if state != store.QuestionAnswered && state != store.QuestionSkipped {
		return store.Question{}, fmt.Errorf("a question closes as answered or skipped, not %q", state)
	}
	if state == store.QuestionSkipped {
		answer = ""
	}
	answer = cut(strings.TrimSpace(answer), store.MaxQuestionText)
	cond, args := s.in("desk_questions")
	res, err := s.db.ExecContext(ctx, `UPDATE desk_questions SET state = ?, answered_turn = ?, answer = ?, closed = ?
		WHERE id = ? AND state = 'open'`+cond, append([]any{state, answeredTurn, answer, now(), id}, args...)...)
	if err != nil {
		return store.Question{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		q, err := s.Question(ctx, id)
		if err != nil {
			return q, err
		}
		return q, fmt.Errorf("%w: question %d is already %s", store.ErrConflict, id, q.State)
	}
	return s.Question(ctx, id)
}

func (s *DB) SetQuestionState(ctx context.Context, id int64, state string) (store.Question, error) {
	closed := now()
	if state == store.QuestionOpen {
		closed = ""
	}
	cond, args := s.in("desk_questions")
	res, err := s.db.ExecContext(ctx, `UPDATE desk_questions SET state = ?, closed = ? WHERE id = ?`+cond, append([]any{state, closed, id}, args...)...)
	if err != nil {
		return store.Question{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return store.Question{}, store.ErrNotFound
	}
	return s.Question(ctx, id)
}

// cut keeps at most n bytes of s, never splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
