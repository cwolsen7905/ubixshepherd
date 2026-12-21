package tenantconf

import (
	"strings"
	"testing"

	"github.com/ubixsys/ubixshepherd/internal/config"
)

// A tenant sets its primary worker, and a repo's, and nothing else of the cluster: the
// role and the controller are the machine's.
func TestTenantSetsItsPrimaryWorker(t *testing.T) {
	doc := []byte("cluster:\n  primary_worker: home\nrepos:\n  app:\n    primary_worker: work\n")
	cfg, err := Compose(nil, doc)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.PrimaryWorker("app"); got != "work" {
		t.Fatalf("the repo's primary worker: %q", got)
	}
	if got := cfg.PrimaryWorker("lib", "gitlab.example.com/g/lib"); got != "home" {
		t.Fatalf("the tenant's primary worker: %q", got)
	}
	machine := config.Default()
	machine.Cluster.Role = config.ClusterRoleController
	if g := Graft(machine, cfg); g.Cluster.PrimaryWorker != "home" || !g.Cluster.IsController() {
		t.Fatalf("grafted: %+v", g.Cluster)
	}
	if err := Check([]byte("cluster:\n  role: controller\n")); err == nil || !strings.Contains(err.Error(), "cluster.role is the machine's setting") {
		t.Fatalf("a tenant set the cluster's role: %v", err)
	}
	if o, err := Origins(nil, doc); err != nil || o["cluster.primary_worker"] != FromTenant {
		t.Fatalf("origins: %v %v", o, err)
	}
	ops, skipped, err := Import([]byte("cluster:\n  controller: https://c.example.com\n  primary_worker: home\n"))
	if err != nil || len(ops) != 1 || strings.Join(ops[0].Path, ".") != "cluster.primary_worker" || len(skipped) != 1 || skipped[0] != "cluster.controller" {
		t.Fatalf("import: %+v %v %v", ops, skipped, err)
	}
}
