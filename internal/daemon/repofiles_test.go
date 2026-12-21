package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/fold"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/store/sqlite"
)

// filesGet is a files read on ts as the operator, in the tenant named ("" the default),
// with its status and raw answer.
func filesGet(t *testing.T, ts *httptest.Server, token, tenant, path string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", ts.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if tenant != "" {
		req.Header.Set(api.TenantHeader, tenant)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestRepoFilesEndpoints(t *testing.T) {
	s, ts := newServer(t)
	ctx := context.Background()
	_, repo := checksRepo(t, s)
	get := func(suffix string, q api.FilesQuery) (int, string) {
		return filesGet(t, ts, s.Token, "", api.PathRepoFiles(repo.ID, suffix, q))
	}

	code, raw := get(api.RepoFilesSuffix, api.FilesQuery{})
	var list fold.FileList
	json.Unmarshal([]byte(raw), &list)
	if code != 200 || list.Ref != "origin/main" || len(list.Entries) != 1 || list.Entries[0].Path != "src" || list.Entries[0].Kind != fold.FileDir {
		t.Fatalf("root: %d %s", code, raw)
	}
	code, raw = get(api.RepoFileSuffix, api.FilesQuery{Path: "src/impl.go"})
	var file fold.FileRead
	json.Unmarshal([]byte(raw), &file)
	if code != 200 || file.Text != "package src\n" || file.Commit != list.Commit {
		t.Fatalf("file: %d %s", code, raw)
	}

	// A lane's HEAD, by name or id.
	wt := filepath.Join(t.TempDir(), "wt")
	gitIn(t, repo.Path, "worktree", "add", "-q", "-b", "feat", wt)
	os.WriteFile(filepath.Join(wt, "lane.txt"), []byte("from the lane\n"), 0o644)
	gitIn(t, wt, "add", ".")
	gitIn(t, wt, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-q", "-m", "lane")
	l, err := s.Store.CreateLane(ctx, store.Lane{RepoID: repo.ID, Name: "feat", Branch: "feat", Base: "main", Worktree: wt, State: store.LaneOpen, Scope: []string{"**"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"lane=feat", fmt.Sprintf("lane_id=%d", l.ID)} {
		code, raw := filesGet(t, ts, s.Token, "", fmt.Sprintf("%s/%d/file?path=lane.txt&%s", api.PathRepos, repo.ID, q))
		if code != 200 || !strings.Contains(raw, `"text":"from the lane\n"`) || !strings.Contains(raw, `"lane":"feat"`) {
			t.Fatalf("lane by %s: %d %s", q, code, raw)
		}
	}

	for _, c := range []struct {
		path string
		want int
	}{
		{api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "../etc/passwd"}), http.StatusBadRequest},
		{api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "/etc/passwd"}), http.StatusBadRequest},
		{api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "src/impl.go", Ref: "main@{1}"}), http.StatusBadRequest},
		{api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "src/impl.go", Ref: "--upload-pack=x"}), http.StatusBadRequest},
		{api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "src"}), http.StatusBadRequest},
		{api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "missing.go"}), http.StatusNotFound},
		{api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "src/impl.go", Ref: "nope"}), http.StatusNotFound},
		{api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "src/impl.go", Lane: "nope"}), http.StatusNotFound},
		{fmt.Sprintf("%s/%d/file?path=a&lane=feat&lane_id=%d", api.PathRepos, repo.ID, l.ID), http.StatusBadRequest},
		{api.PathRepoFiles(9999, api.RepoFilesSuffix, api.FilesQuery{}), http.StatusNotFound},
	} {
		if code, raw := filesGet(t, ts, s.Token, "", c.path); code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.path, code, c.want, raw)
		}
	}
	// An agent's worker token reads its own tree itself.
	run, _ := s.Store.CreateRun(ctx, store.Run{LaneID: l.ID, Agent: "claude", Prompt: "x", State: store.RunRunning})
	worker, _ := s.MintWorker(run.ID)
	if code, _ := filesGet(t, ts, worker, "", api.PathRepoFiles(repo.ID, api.RepoFilesSuffix, api.FilesQuery{})); !denied(code) {
		t.Fatalf("a worker token: %d", code)
	}
}

// The history reads: the commits that touched a path, the last commit of each entry of a
// directory, and the refs, with the files reads' checks.
func TestRepoHistoryEndpoints(t *testing.T) {
	s, ts := newServer(t)
	_, repo := checksRepo(t, s)
	get := func(suffix string, q api.FilesQuery) (int, string) {
		return filesGet(t, ts, s.Token, "", api.PathRepoFiles(repo.ID, suffix, q))
	}
	code, raw := get(api.RepoCommitsSuffix, api.FilesQuery{Path: "src/impl.go", Max: 1})
	var h fold.FileHistory
	json.Unmarshal([]byte(raw), &h)
	if code != 200 || h.Ref != "origin/main" || len(h.Commits) != 1 || h.Commits[0].Subject == "" || h.Path != "src/impl.go" {
		t.Fatalf("commits: %d %s", code, raw)
	}
	code, raw = get(api.RepoLastCommitsSuffix, api.FilesQuery{})
	var d fold.DirCommits
	json.Unmarshal([]byte(raw), &d)
	if code != 200 || d.Entries["src"].Commit != h.Commits[0].Commit || d.Partial {
		t.Fatalf("last commits: %d %s", code, raw)
	}
	code, raw = get(api.RepoRefsSuffix, api.FilesQuery{})
	var refs fold.RefList
	json.Unmarshal([]byte(raw), &refs)
	if code != 200 || len(refs.Remote) == 0 || refs.Remote[0].Name != "origin/main" || refs.Commit != h.Commit {
		t.Fatalf("refs: %d %s", code, raw)
	}
	for _, c := range []struct {
		path string
		want int
	}{
		{api.PathRepoFiles(repo.ID, api.RepoCommitsSuffix, api.FilesQuery{Path: "../x"}), http.StatusBadRequest},
		{api.PathRepoFiles(repo.ID, api.RepoCommitsSuffix, api.FilesQuery{Path: "missing.go"}), http.StatusNotFound},
		{fmt.Sprintf("%s/%d/commits?max=x", api.PathRepos, repo.ID), http.StatusBadRequest},
		{api.PathRepoFiles(repo.ID, api.RepoLastCommitsSuffix, api.FilesQuery{Path: "src/impl.go"}), http.StatusBadRequest},
		{api.PathRepoFiles(repo.ID, api.RepoLastCommitsSuffix, api.FilesQuery{Ref: "nope"}), http.StatusNotFound},
		{api.PathRepoFiles(repo.ID, api.RepoRefsSuffix, api.FilesQuery{Ref: "a..b"}), http.StatusBadRequest},
		{api.PathRepoFiles(9999, api.RepoRefsSuffix, api.FilesQuery{}), http.StatusNotFound},
	} {
		if code, raw := filesGet(t, ts, s.Token, "", c.path); code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.path, code, c.want, raw)
		}
	}
}

// Another tenant's repo, and its lane, answer as ones that do not exist, though the repo
// is real and holds the file asked for.
func TestRepoFilesStayInTheirTenant(t *testing.T) {
	s, ts := newServer(t)
	_, repo := checksRepo(t, s)
	dir := s.Store.(*sqlite.DB).Users().(interface {
		AddTenant(ctx context.Context, slug, name, owner string, now time.Time) (store.Tenant, error)
	})
	if _, err := dir.AddTenant(context.Background(), "other", "Other", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	l, err := s.Store.CreateLane(context.Background(), store.Lane{RepoID: repo.ID, Name: "feat", Branch: "feat", Worktree: repo.Path, State: store.LaneOpen, Scope: []string{"**"}})
	if err != nil {
		t.Fatal(err)
	}
	mine := api.PathRepoFiles(repo.ID, api.RepoFileSuffix, api.FilesQuery{Path: "src/impl.go"})
	if code, body := filesGet(t, ts, s.Token, "", mine); code != 200 {
		t.Fatalf("its own tenant: %d %s", code, body)
	}
	const none = 987654
	for _, suffix := range []string{api.RepoFilesSuffix, api.RepoFileSuffix, api.RepoCommitsSuffix, api.RepoLastCommitsSuffix, api.RepoRefsSuffix} {
		q := api.FilesQuery{Path: "src/impl.go"}
		if suffix == api.RepoFilesSuffix || suffix == api.RepoLastCommitsSuffix {
			q.Path = "src"
		}
		c1, a1 := filesGet(t, ts, s.Token, "other", api.PathRepoFiles(repo.ID, suffix, q))
		c2, a2 := filesGet(t, ts, s.Token, "other", api.PathRepoFiles(none, suffix, q))
		if c1 != http.StatusNotFound || c1 != c2 || strings.Replace(a1, fmt.Sprint(repo.ID), fmt.Sprint(none), 1) != a2 {
			t.Fatalf("%s: another tenant's repo answers unlike none:\n %d %s\n %d %s", suffix, c1, a1, c2, a2)
		}
		if strings.Contains(a1, "package src") {
			t.Fatalf("%s: the file leaked: %s", suffix, a1)
		}
	}
	// A lane id of the default tenant's, named from the other tenant, is no lane either.
	c, a := filesGet(t, ts, s.Token, "other", fmt.Sprintf("%s/%d/file?path=src/impl.go&lane_id=%d", api.PathRepos, repo.ID, l.ID))
	if c != http.StatusNotFound || strings.Contains(a, "package src") {
		t.Fatalf("another tenant's lane: %d %s", c, a)
	}
}

// A controller reads a worker's repo files through the link, the worker's own answer, and
// only in the worker's tenant.
func TestRepoFilesThroughTheLink(t *testing.T) {
	fastLink(t)
	ts := &tenantStore{}
	ts.tenant.Store(store.DefaultTenantID)
	h := newControllerRigWith(t, func(db *sqlite.DB) store.Store { ts.DB = db; return ts })
	m := newActingWorker(t, h, nil)
	stop := linkAs(t, h, m.node, "work")
	for _, p := range []string{
		api.PathRepoFiles(m.repo, api.RepoFilesSuffix, api.FilesQuery{}),
		api.PathRepoFiles(m.repo, api.RepoFileSuffix, api.FilesQuery{Path: "README.md"}),
		api.PathRepoFiles(m.repo, api.RepoCommitsSuffix, api.FilesQuery{Path: "README.md"}),
		api.PathRepoFiles(m.repo, api.RepoLastCommitsSuffix, api.FilesQuery{}),
		api.PathRepoFiles(m.repo, api.RepoRefsSuffix, api.FilesQuery{}),
	} {
		code, got, raw := h.read("", "work", p)
		wantCode, want := m.own(p)
		if code != 200 || wantCode != 200 || !got.Online || got.Status != 200 {
			t.Fatalf("%s: %d (worker %d): %s", p, code, wantCode, raw)
		}
		if body := decoded(t, got.Body); !reflect.DeepEqual(body, want) {
			t.Fatalf("%s through the link:\n %v\nthe worker's own:\n %v", p, body, want)
		}
	}
	file := api.PathRepoFiles(m.repo, api.RepoFileSuffix, api.FilesQuery{Path: "README.md"})
	if _, got, _ := h.read("", "work", file); !strings.Contains(string(got.Body), `"text":"hi\n"`) {
		t.Fatalf("the file through the link: %s", got.Body)
	}
	// The worker's checks hold through the link too.
	if code, got, raw := h.read("", "work", api.PathRepoFiles(m.repo, api.RepoFileSuffix, api.FilesQuery{Path: "../x"})); code != http.StatusBadRequest || got.Status != http.StatusBadRequest {
		t.Fatalf("a path out of the repo through the link: %d %s", code, raw)
	}

	// Moved to another tenant, the worker answers the default tenant's caller as none,
	// and its own tenant's as before.
	ts.tenant.Store(otherTenant)
	if code, got, raw := h.read("acme", "work", file); code != 200 || got.Stale || got.Status != 200 {
		t.Fatalf("a read in the worker's own tenant: %d %s", code, raw)
	}
	same := func(when string) {
		t.Helper()
		c1, _, a1 := h.read("", "work", file)
		c2, _, a2 := h.read("", "nobody", file)
		if c1 != http.StatusNotFound || c1 != c2 || strings.Replace(a1, "no worker work", "no worker nobody", 1) != a2 || strings.Contains(a1, "hi\\n") {
			t.Fatalf("%s, another tenant's worker answers unlike none:\n %d %s\n %d %s", when, c1, a1, c2, a2)
		}
	}
	same("online")
	stop()
	eventually(t, "offline", func() bool { mb, _ := workerOf(h.cluster(), "work"); return !mb.Online })
	same("offline, with a last answer kept")
	if code, got, _ := h.read("acme", "work", file); code != 200 || !got.Stale || !strings.Contains(string(got.Body), `"text":"hi\n"`) {
		t.Fatalf("the stale read in its own tenant: %d %+v", code, got)
	}
}

// A file's text read through a worker always fits one link reply, however much JSON
// escaping grows it: a byte is at most six once escaped (\u00XX), with room left for the
// rest of the answer.
func TestRepoFileTextFitsALinkReply(t *testing.T) {
	if worst := 6*fold.MaxFileText + 16<<10; worst > api.MaxReplyBody {
		t.Fatalf("a %d-byte file escapes to up to %d bytes, over the link's %d", fold.MaxFileText, worst, api.MaxReplyBody)
	}
}
