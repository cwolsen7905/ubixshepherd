package store

import (
	"context"
	"time"
)

// Worker is a daemon enrolled on a controller: a laptop or other machine that links in
// (docs/cluster.md). The controller knows it by Name, and by the daemon id the worker
// presented when it enrolled.
type Worker struct {
	Name string
	// DaemonID is the id the worker enrolled with; "" until it has.
	DaemonID string
	// PendingID is a different id the worker presented at a link since: it is refused
	// until the person confirms it.
	PendingID string
	// Enrolled says the worker holds a credential.
	Enrolled bool
	// CodeUntil is when an unspent enrolment code ends; zero when there is none.
	CodeUntil    time.Time
	Version      string
	APILevel     int
	Capabilities []string
	Created      time.Time
	// LastSeen is when the worker's link last ended or was last heard from.
	LastSeen time.Time
	// Owner is the user whose own worker it is, by id; 0 is nobody's (the operator added
	// it, or it was added before workers had owners).
	Owner int64
}

// WorkerStore keeps the controller's workers and their link credentials. It is a
// separate interface from Store, which other stores need not implement.
type WorkerStore interface {
	// AddWorker creates a worker with a one-time enrolment code (kept as codeHash). A
	// name that exists and holds a credential is an ErrConflict; one that does not
	// has its code replaced.
	AddWorker(ctx context.Context, name, codeHash string, until time.Time) error
	Workers(ctx context.Context) ([]Worker, error)
	// Enrol spends the code: it records the worker's daemon id and a credential
	// (credHash) in one step, and returns the worker's name. An unknown, spent or
	// expired code is an ErrNotFound.
	Enrol(ctx context.Context, codeHash, daemonID, credID, credHash string, now time.Time) (string, error)
	// CredentialWorker finds the worker a credential belongs to; ErrNotFound if it is
	// unknown or revoked.
	CredentialWorker(ctx context.Context, credHash string) (name string, err error)
	// Handshake records what a worker reported at its link.
	Handshake(ctx context.Context, name, version string, apiLevel int, caps []string, seen time.Time) error
	// Seen records when a worker's link was last up.
	Seen(ctx context.Context, name string, seen time.Time) error
	// SetPendingID holds a changed daemon id until it is confirmed.
	SetPendingID(ctx context.Context, name, id string) error
	// ConfirmID accepts the pending id as the worker's own; ErrNotFound when none waits.
	ConfirmID(ctx context.Context, name string) error
	// RevokeWorker deletes the worker's credentials; the worker stays listed.
	RevokeWorker(ctx context.Context, name string) error
	// RemoveWorker deletes the worker and its credentials.
	RemoveWorker(ctx context.Context, name string) error
	// SetOwner records whose own worker it is (0: nobody's); ErrNotFound for no worker.
	SetOwner(ctx context.Context, name string, user int64) error

	// FileWorkerFeed files each of a worker's feed items not filed before (by the worker,
	// the source of its ids, and the item's own id) in the tenant's feed, as one of the
	// tenant's items, and returns how many were new: a repeat files nothing. The source is
	// the worker's daemon id and the epoch of its feed, so a worker whose store was
	// replaced, and whose ids start again, is a new source and is filed.
	FileWorkerFeed(ctx context.Context, worker, source string, tenant int64, items []WorkerFeedItem) (int, error)
	// WorkerFeedAfter is the last of a worker's own feed ids filed from the source, 0 for
	// none; known says anything was filed from the worker at all.
	WorkerFeedAfter(ctx context.Context, worker, source string) (after int64, known bool, err error)
	// PutWorkerLanes replaces the worker's open lanes with these; AddWorkerLane records
	// one more (a lane just opened through it), keeping an origin already known.
	PutWorkerLanes(ctx context.Context, worker string, tenant int64, lanes []WorkerLane) error
	AddWorkerLane(ctx context.Context, worker string, tenant int64, lane WorkerLane) error
	// WorkerLanes are the lanes of the tenant's workers.
	WorkerLanes(ctx context.Context, tenant int64) ([]WorkerLane, error)
}

// WorkerFeedItem is one of a worker's feed items, by the worker's own id (Seq).
type WorkerFeedItem struct {
	Seq        int64
	Kind, Text string
	Created    time.Time
}

// WorkerLane is a lane that lives on a worker: its id there, its name, and its repo's
// normalised origin ("" until the worker reports it).
type WorkerLane struct {
	Worker       string
	ID           int64
	Name, Origin string
}
