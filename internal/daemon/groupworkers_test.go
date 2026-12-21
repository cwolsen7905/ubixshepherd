package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/api"
	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/store"
	"github.com/ubixsys/ubixshepherd/internal/store/sqlite"
)

func TestLooksLikeOrigin(t *testing.T) {
	for m, want := range map[string]bool{
		"app":                                  false,
		"group/app":                            false,
		"gitlab.example.com/group/app":         true,
		"git@gitlab.example.com:group/app.git": true,
		"https://GitLab.Example.com/group/app.git": true,
		"ssh://git@host.example.com:2222/g/app":    true,
		"example.com":                              false,
	} {
		if got := looksLikeOrigin(m); got != want {
			t.Errorf("looksLikeOrigin(%q) = %v, want %v", m, got, want)
		}
	}
}

// A member matches by the controller's own repo's remote, by being written as a remote in
// any form, or by the name a worker gives its repo; an origin is in one group only.
func TestGroupOrigins(t *testing.T) {
	held := []api.GroupWorkerRepo{
		{Worker: "home", Name: "lib", Origin: "github.com/example/lib"},
		{Worker: "work", Name: "app", Origin: "gitlab.example.com/group/app"},
		{Worker: "work", Name: "site", Origin: "gitlab.example.com/group/site"},
		{Worker: "work", Name: "other", Origin: "gitlab.example.com/group/other"},
	}
	local := map[string]string{"docs": "gitlab.example.com/group/docs", "bare": ""}
	cfg := config.Config{Groups: map[string]config.Group{
		"shop":  {Repos: []string{"https://GitLab.Example.com/group/app.git", "git@github.com:Example/lib.git", "docs"}},
		"web":   {Repos: []string{"site", "bare"}},
		"zlast": {Repos: []string{"gitlab.example.com/group/site"}},
	}}
	got := groupOrigins(cfg, local, held)
	want := map[string]string{
		"gitlab.example.com/group/app":  "shop",
		"github.com/example/lib":        "shop",
		"gitlab.example.com/group/docs": "shop",
		"gitlab.example.com/group/site": "web",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groupOrigins = %v, want %v", got, want)
	}
}

// controllerWorld is groupWorld on a controller whose worker "work" is online with app
// and site, and has lanes stored on app and site, and one with no origin yet, all in the
// tenant the store gives the worker.
func controllerWorld(t *testing.T, s *Server) {
	t.Helper()
	groupWorld(t, s)
	cfg := s.LiveConfig()
	cfg.Cluster.Role = config.ClusterRoleController
	cfg.Groups = map[string]config.Group{"shop": {Repos: []string{"app", "git@gitlab.example.com:Group/Site.git"}}}
	s.applyConfig(cfg)
	ctx := context.Background()
	s.cluster.mu.Lock()
	if s.cluster.links == nil {
		s.cluster.links = map[string]*liveLink{}
	}
	s.cluster.links["work"] = &liveLink{repos: []api.LinkRepo{
		{Origin: "gitlab.example.com/group/site", Name: "site"},
		{Origin: "github.com/example/tool", Name: "tool"},
	}}
	s.cluster.mu.Unlock()
	tenant := s.workerTenant(ctx, "work")
	if err := s.workerStore().PutWorkerLanes(ctx, "work", tenant, []store.WorkerLane{
		{ID: 7, Name: "feat-site", Origin: "gitlab.example.com/group/site"},
		{ID: 8, Name: "feat-tool", Origin: "github.com/example/tool"},
		{ID: 9, Name: "just-opened"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.workerStore().PutWorkerLanes(ctx, "home", tenant, []store.WorkerLane{
		{ID: 3, Name: "fix-site", Origin: "gitlab.example.com/group/site"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGroupsIncludeWorkerRepos(t *testing.T) {
	s, ts := newServer(t)
	controllerWorld(t, s)

	var list api.GroupList
	if code := call(t, ts, s.Token, "GET", api.PathGroups, nil, &list); code != http.StatusOK || len(list.Groups) != 2 {
		t.Fatalf("list: %d %+v", code, list)
	}
	shop, un := list.Groups[0], list.Groups[1]
	wantRepos := []api.GroupWorkerRepo{{Worker: "work", Name: "site", Origin: "gitlab.example.com/group/site"}}
	if !reflect.DeepEqual(shop.WorkerRepos, wantRepos) {
		t.Errorf("shop's worker repos: %+v", shop.WorkerRepos)
	}
	wantLanes := []api.GroupWorkerLane{
		{Worker: "home", ID: 3, Name: "fix-site", Origin: "gitlab.example.com/group/site"},
		{Worker: "work", ID: 7, Name: "feat-site", Origin: "gitlab.example.com/group/site", Repo: "site", Online: true},
	}
	if !reflect.DeepEqual(shop.WorkerLanes, wantLanes) {
		t.Errorf("shop's worker lanes: %+v", shop.WorkerLanes)
	}
	if shop.Lanes != 1 {
		t.Errorf("shop's own lanes: %d", shop.Lanes)
	}
	if len(un.WorkerRepos) != 1 || un.WorkerRepos[0].Name != "tool" || len(un.WorkerLanes) != 1 || un.WorkerLanes[0].ID != 8 {
		t.Errorf("unassigned: %+v", un)
	}

	var d api.GroupDetail
	call(t, ts, s.Token, "GET", api.PathGroup("shop"), nil, &d)
	if !reflect.DeepEqual(d.WorkerRepos, wantRepos) || !reflect.DeepEqual(d.WorkerLanes, wantLanes) {
		t.Errorf("shop's detail: %+v %+v", d.WorkerRepos, d.WorkerLanes)
	}

	// Not a controller: no worker's repos or lanes, whatever the store holds.
	cfg := s.LiveConfig()
	cfg.Cluster.Role = ""
	s.applyConfig(cfg)
	list = api.GroupList{}
	call(t, ts, s.Token, "GET", api.PathGroups, nil, &list)
	if len(list.Groups) == 0 || list.Groups[0].WorkerRepos != nil || list.Groups[0].WorkerLanes != nil {
		t.Errorf("alone: %+v", list.Groups)
	}
}

// A worker in another tenant adds nothing to the caller's groups.
func TestGroupsWorkerReposStayInTheirTenant(t *testing.T) {
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := &tenantStore{DB: db}
	st.tenant.Store(2)
	s, err := NewServer(st, config.Default(), "/cfg", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.DeskAgent = nopDesk{}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	t.Cleanup(s.Close)
	controllerWorld(t, s)

	var list api.GroupList
	call(t, ts, s.Token, "GET", api.PathGroups, nil, &list)
	for _, p := range list.Groups {
		if len(p.WorkerRepos) != 0 || len(p.WorkerLanes) != 0 {
			t.Errorf("the default tenant sees another tenant's worker: %+v", p)
		}
	}
}
