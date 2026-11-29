package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/store"
)

func TestWorkerEnrolment(t *testing.T) {
	ctx := context.Background()
	db, path := open(t)
	m := db.Workers()
	now := time.Now()
	if err := m.AddWorker(ctx, "work", "codehash", now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Enrol(ctx, "wrong", "id1", "c1", "h1", now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("wrong code: %v", err)
	}
	if _, err := m.Enrol(ctx, "codehash", "id1", "c1", "h1", now.Add(6*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired code: %v", err)
	}
	if name, err := m.Enrol(ctx, "codehash", "id1", "c1", "h1", now); err != nil || name != "work" {
		t.Fatalf("enrol: %q %v", name, err)
	}
	if _, err := m.Enrol(ctx, "codehash", "id2", "c2", "h2", now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a spent code worked again: %v", err)
	}
	if err := m.AddWorker(ctx, "work", "again", now.Add(time.Minute)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("add of an enrolled name: %v", err)
	}
	if n, err := m.CredentialWorker(ctx, "h1"); err != nil || n != "work" {
		t.Fatalf("credential: %q %v", n, err)
	}
	db.Close()
	db, err := Open(ctx, path) // a restart keeps them
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m = db.Workers()
	if err := m.Handshake(ctx, "work", "1.2.3", 4, []string{"status"}, now); err != nil {
		t.Fatal(err)
	}
	ms, _ := m.Workers(ctx)
	if len(ms) != 1 || !ms[0].Enrolled || ms[0].DaemonID != "id1" || ms[0].APILevel != 4 || ms[0].Capabilities[0] != "status" || !ms[0].CodeUntil.IsZero() {
		t.Fatalf("worker: %+v", ms)
	}
	if err := m.ConfirmID(ctx, "work"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("confirm with nothing pending: %v", err)
	}
	m.SetPendingID(ctx, "work", "id9")
	if err := m.ConfirmID(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if ms, _ = m.Workers(ctx); ms[0].DaemonID != "id9" || ms[0].PendingID != "" {
		t.Fatalf("after confirm: %+v", ms[0])
	}
	if err := m.RevokeWorker(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CredentialWorker(ctx, "h1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked credential: %v", err)
	}
	if ms, _ = m.Workers(ctx); len(ms) != 1 || ms[0].Enrolled {
		t.Fatalf("revoked worker: %+v", ms)
	}
	if err := m.RemoveWorker(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if ms, _ = m.Workers(ctx); len(ms) != 0 {
		t.Fatalf("removed worker: %+v", ms)
	}
}

// A worker's owner is recorded, kept across a restart, and nobody's until set.
func TestWorkerOwner(t *testing.T) {
	ctx := context.Background()
	db, path := open(t)
	m := db.Workers()
	if err := m.AddWorker(ctx, "work", "codehash", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if ms, _ := m.Workers(ctx); ms[0].Owner != 0 {
		t.Fatalf("a new worker's owner: %d", ms[0].Owner)
	}
	if err := m.SetOwner(ctx, "work", 7); err != nil {
		t.Fatal(err)
	}
	if err := m.SetOwner(ctx, "nobody", 7); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("owner of no worker: %v", err)
	}
	db.Close()
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if ms, _ := db.Workers().Workers(ctx); ms[0].Owner != 7 {
		t.Fatalf("owner after a restart: %d", ms[0].Owner)
	}
}

// A worker's feed items are filed once each, in its tenant's feed; its lanes are replaced
// by each report, kept per tenant, and go with the worker.
func TestWorkerEventsAndLanes(t *testing.T) {
	ctx := context.Background()
	db, _ := open(t)
	if _, err := db.db.Exec(`INSERT INTO tenants (id, slug, name, created) VALUES (2, 'acme', 'Acme', '2026-11-28T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	m := db.Workers()
	if err := m.AddWorker(ctx, "work", "c", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	items := []store.WorkerFeedItem{{Seq: 4, Kind: store.FeedDecision, Text: "on work: asks"}, {Seq: 5, Kind: store.FeedRunPassed, Text: "on work: passed"}}
	if n, err := m.FileWorkerFeed(ctx, "work", "d1/e1", 2, items); err != nil || n != 2 {
		t.Fatalf("file: %d %v", n, err)
	}
	if n, err := m.FileWorkerFeed(ctx, "work", "d1/e1", 2, append(items, store.WorkerFeedItem{Seq: 6, Kind: store.FeedRunFailed, Text: "on work: failed"})); err != nil || n != 1 {
		t.Fatalf("file again: %d %v", n, err)
	}
	if after, known, _ := m.WorkerFeedAfter(ctx, "work", "d1/e1"); after != 6 || !known {
		t.Fatalf("after: %d %v", after, known)
	}
	// Another source (a replaced store, its ids starting again) is filed, and has its own
	// cursor.
	if after, known, _ := m.WorkerFeedAfter(ctx, "work", "d1/e2"); after != 0 || !known {
		t.Fatalf("a new source's cursor: %d %v", after, known)
	}
	if n, err := m.FileWorkerFeed(ctx, "work", "d1/e2", 2, items[:1]); err != nil || n != 1 {
		t.Fatalf("a new source's first item: %d %v", n, err)
	}
	if _, known, _ := m.WorkerFeedAfter(ctx, "home", "d9/e1"); known {
		t.Fatal("a worker that filed nothing is known")
	}
	if mine, _ := db.ForTenant(2).Feed(ctx, 0, 10); len(mine) != 4 || mine[0].Ref != 0 {
		t.Fatalf("the tenant's feed: %+v", mine)
	}
	if other, _ := db.ForTenant(store.DefaultTenantID).Feed(ctx, 0, 10); len(other) != 0 {
		t.Fatalf("another tenant's feed: %+v", other)
	}
	if err := m.AddWorkerLane(ctx, "work", 2, store.WorkerLane{ID: 3, Name: "feat-x"}); err != nil {
		t.Fatal(err)
	}
	if err := m.AddWorkerLane(ctx, "work", 2, store.WorkerLane{ID: 3, Name: "feat-x", Origin: "g.example.com/a"}); err != nil {
		t.Fatal(err)
	}
	if err := m.AddWorkerLane(ctx, "work", 2, store.WorkerLane{ID: 3, Name: "feat-x"}); err != nil {
		t.Fatal(err)
	}
	if ls, _ := m.WorkerLanes(ctx, 2); len(ls) != 1 || ls[0].Origin != "g.example.com/a" || ls[0].Worker != "work" {
		t.Fatalf("lanes: %+v", ls)
	}
	if err := m.PutWorkerLanes(ctx, "work", 2, []store.WorkerLane{{ID: 8, Name: "fix-y", Origin: "g.example.com/a"}}); err != nil {
		t.Fatal(err)
	}
	if ls, _ := m.WorkerLanes(ctx, 2); len(ls) != 1 || ls[0].ID != 8 {
		t.Fatalf("lanes after a report: %+v", ls)
	}
	if ls, _ := m.WorkerLanes(ctx, store.DefaultTenantID); len(ls) != 0 {
		t.Fatalf("another tenant's lanes: %+v", ls)
	}
	if err := m.RemoveWorker(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if ls, _ := m.WorkerLanes(ctx, 2); len(ls) != 0 {
		t.Fatalf("a removed worker's lanes: %+v", ls)
	}
	if after, known, _ := m.WorkerFeedAfter(ctx, "work", "d1/e1"); after != 0 || known {
		t.Fatalf("a removed worker's cursor: %d %v", after, known)
	}
}
