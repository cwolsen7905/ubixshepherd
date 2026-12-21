package store

import (
	"errors"
	"time"
)

// Desk question states: a question the front desk asked the person is open until the
// person answers it or skips it.
const (
	QuestionOpen     = "open"
	QuestionAnswered = "answered"
	QuestionSkipped  = "skipped"
	// QuestionOutdated: the upkeep pass closed it because what it was about is closed or
	// done. It can be reopened.
	QuestionOutdated = "outdated"
)

// MaxQuestionText bounds a question's text; longer text is cut. An answer is cut the same.
const MaxQuestionText = 2000

// MaxQuestionOptions bounds a question's options, and MaxQuestionOption each one's text.
const (
	MaxQuestionOptions = 12
	MaxQuestionOption  = 300
)

// Question is something the front desk asked the person in a reply, marked by the desk
// with question_open, or recorded by Shepherd from the reply's "Needs you:" section when
// the desk forgot (Auto). It waits in the "Waiting on you" list until cleared.
type Question struct {
	ID          int64 `json:"id"`
	WorkspaceID int64 `json:"workspace_id"`
	// Turn is the desk turn the question was asked in: the thread message it belongs to.
	Turn    int64 `json:"turn"`
	TopicID int64 `json:"topic_id,omitempty"`
	// Repo, LaneID and NextID say what the question is about: a repo's name plus a lane
	// or a next-up item. All are optional: the desk may open a question that names none.
	Repo   string `json:"repo,omitempty"`
	LaneID int64  `json:"lane_id,omitempty"`
	NextID int64  `json:"next_id,omitempty"`
	Text   string `json:"text"`
	// Options are the choices the person can pick, as a decision's are; Recommendation
	// is the desk's pick and why. Both are optional: a question with none takes words.
	Options        []string `json:"options,omitempty"`
	Recommendation string   `json:"recommendation,omitempty"`
	State          string   `json:"state"`
	// Answer is the person's answer in their own words, once answered; empty while open,
	// when skipped, or when the desk marked it answered by a message it could not read.
	Answer string `json:"answer,omitempty"`
	// Auto says Shepherd recorded it from the reply's "Needs you" section because the
	// desk asked without calling question_open.
	Auto bool `json:"auto,omitempty"`
	// AnsweredTurn is the person's turn that answered it; 0 while open or when skipped.
	AnsweredTurn int64      `json:"answered_turn,omitempty"`
	Created      time.Time  `json:"created"`
	Closed       *time.Time `json:"closed,omitempty"`
}

// ErrNoAbout is why a question is refused: it names nothing it is about.
var ErrNoAbout = errors.New("a question needs a repo and a lane or a next-up item it is about")

// HasAbout reports whether the question names what it is about.
func (q Question) HasAbout() bool { return q.Repo != "" && (q.LaneID != 0 || q.NextID != 0) }
