// Package tenantconf is a tenant's own settings, kept in the store as a YAML document in
// config.yaml's own shape, and how they combine with the file (docs/tenant-settings.md).
//
// The document holds only the sections a tenant owns: repo profiles (defaults and repos),
// groups, the model policy, keep-going's limits, the desk's settings, the daily budget,
// and the primary worker a controller reads its repos from. The rest of the file (where the daemon listens, its cluster, the web UI, update
// checks) is the machine's and stays in the file.
//
// The rule that combines them is one sentence: the store overrides the file per key. A
// mapping in both is merged key by key, all the way down; any other value (a string, a
// number, a list) set in the store replaces the file's whole. A key the store does not
// set keeps the file's value, and a key neither sets keeps its default. Origins says, for
// each value set, which of the two it came from.
//
// Only the default tenant has a file under it: it is the tenant a daemon on its own keeps
// its repos in. Every other tenant's settings lie over the built-in defaults alone, so one
// tenant never inherits another's repo names or briefs from the machine's file.
package tenantconf

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ubixsys/ubixshepherd/internal/config"
	"github.com/ubixsys/ubixshepherd/internal/configedit"
)

// Sections are the top-level keys of config.yaml a tenant's settings may set. Named are
// those whose entries are keyed by name (one per repo, group or agent). A document that
// still says projects, the old name of groups, is read as groups (configedit.Renamed).
var (
	Sections = []string{"defaults", "repos", "groups", "models", "keep_going", "desk", "daemon", "cluster"}
	Named    = []string{"repos", "groups", "models"}
	// DaemonKeys are the keys under daemon a tenant may set: its daily spend. Where the
	// daemon listens and how it runs are the machine's.
	DaemonKeys = []string{"budget", "budget_cap"}
	// ClusterKeys are the keys under cluster a tenant may set: the worker its repos' files
	// are read from first. The cluster's role and controller are the machine's.
	ClusterKeys = []string{"primary_worker"}
	// Partial are the sections a tenant may set only some keys of, with those keys.
	Partial = map[string][]string{"daemon": DaemonKeys, "cluster": ClusterKeys}
)

// Origins of a value.
const (
	FromTenant = "tenant"
	FromFile   = "file"
)

// tree parses a YAML document into its top-level mapping; an empty document is an empty
// map. A key under its old name (configedit.Renamed) is read under the new one; both
// set is an error.
func tree(doc []byte) (map[string]any, error) {
	var m map[string]any
	if err := yaml.Unmarshal(doc, &m); err != nil {
		return nil, fmt.Errorf("not a YAML mapping: %w", err)
	}
	if m == nil {
		m = map[string]any{}
	}
	for _, old := range slices.Sorted(maps.Keys(configedit.Renamed)) {
		v, ok := m[old]
		if !ok {
			continue
		}
		now := configedit.Renamed[old]
		if _, both := m[now]; both {
			return nil, fmt.Errorf("%s and %s are both set: %s is the old name of %s; move its entries under %s", now, old, old, now, now)
		}
		delete(m, old)
		m[now] = v
	}
	return m, nil
}

// Migrate renames the keys a settings document still has under an old name
// (configedit.Renamed), keeping their entries and comments. changed is false, and out is
// doc, when it has none.
func Migrate(doc []byte) (out []byte, changed bool, err error) {
	if !configedit.HasRenamed(doc) {
		return doc, false, nil
	}
	out, err = configedit.Edit(doc, nil)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// Check says what is wrong with a settings document on its own: it must be a mapping
// whose keys are Sections, and under a Partial section only its keys.
func Check(doc []byte) error {
	m, err := tree(doc)
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(Sections, k) {
			errs = append(errs, fmt.Errorf("%s is the machine's setting, not a tenant's: a tenant sets %s", k, strings.Join(Sections, ", ")))
			continue
		}
		keys, partial := Partial[k]
		if !partial || m[k] == nil {
			continue
		}
		d, ok := m[k].(map[string]any)
		if !ok {
			errs = append(errs, fmt.Errorf("%s is a section", k))
			continue
		}
		for _, dk := range slices.Sorted(maps.Keys(d)) {
			if !slices.Contains(keys, dk) {
				errs = append(errs, fmt.Errorf("%s.%s is the machine's setting, not a tenant's: under %s a tenant sets %s", k, dk, k, strings.Join(keys, ", ")))
			}
		}
	}
	return errors.Join(errs...)
}

// Layer is base with over laid on it, per key (the package's rule), as YAML. Either may
// be empty. Comments are not kept: the result is for reading, not for writing back.
func Layer(base, over []byte) ([]byte, error) {
	b, err := tree(base)
	if err != nil {
		return nil, fmt.Errorf("the file: %w", err)
	}
	o, err := tree(over)
	if err != nil {
		return nil, fmt.Errorf("the tenant's settings: %w", err)
	}
	return yaml.Marshal(layer(b, o))
}

func layer(base, over map[string]any) map[string]any {
	out := maps.Clone(base)
	for k, v := range over {
		bm, bok := out[k].(map[string]any)
		om, ook := v.(map[string]any)
		switch {
		case bok && ook:
			out[k] = layer(bm, om)
		case v == nil && out[k] != nil:
			// An empty entry ("repos: {api: }") names it and sets nothing.
		default:
			out[k] = v
		}
	}
	return out
}

// Compose is the config a tenant runs on: base (the file's bytes, or nil) with the
// tenant's settings over it, read and validated as the file is.
func Compose(base, over []byte) (config.Config, error) {
	if err := Check(over); err != nil {
		return config.Config{}, err
	}
	b, err := Layer(base, over)
	if err != nil {
		return config.Config{}, err
	}
	return config.Parse(b)
}

// Origins names where each value a tenant's settings or the file sets came from, by its
// dotted path within Sections (repos.api.autonomy.push): FromTenant or FromFile. A path
// set by neither has its default and is not listed. Lists and other values that are not
// mappings are one path each.
func Origins(base, over []byte) (map[string]string, error) {
	b, err := tree(base)
	if err != nil {
		return nil, err
	}
	o, err := tree(over)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	keep := func(m map[string]any) map[string]any {
		k := map[string]any{}
		for _, s := range Sections {
			if v, ok := m[s]; ok {
				k[s] = v
			}
		}
		for sec, keys := range Partial {
			if d, ok := k[sec].(map[string]any); ok {
				dd := map[string]any{}
				for _, dk := range keys {
					if v, ok := d[dk]; ok {
						dd[dk] = v
					}
				}
				k[sec] = dd
			}
		}
		return k
	}
	for _, p := range leaves("", keep(b)) {
		out[p] = FromFile
	}
	for _, p := range leaves("", keep(o)) {
		out[p] = FromTenant
	}
	return out, nil
}

// leaves are the dotted paths of the values a map sets. An empty or nil mapping that
// names an entry (a repo with no overrides) is a leaf of its own.
func leaves(prefix string, m map[string]any) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if sub, ok := m[k].(map[string]any); ok && len(sub) > 0 {
			out = append(out, leaves(prefix+k+".", sub)...)
			continue
		}
		out = append(out, prefix+k)
	}
	return out
}

// Import is what a config.yaml would write into a tenant's settings: one change per
// entry, so a repo, group or model policy the file names replaces the tenant's entry of
// the same name whole and leaves the others; and one per other section, replacing it
// whole. Doing it again changes nothing. Skipped names the file's top-level sections
// that are the machine's and are not imported. The file must load as a config.
func Import(file []byte) (ops []configedit.Op, skipped []string, err error) {
	if _, err := config.Parse(file); err != nil {
		return nil, nil, fmt.Errorf("the file does not load as a config: %w", err)
	}
	m, err := tree(file)
	if err != nil {
		return nil, nil, err
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v := m[k]
		switch {
		case !slices.Contains(Sections, k):
			skipped = append(skipped, k)
		case Partial[k] != nil:
			d, _ := v.(map[string]any)
			for _, dk := range slices.Sorted(maps.Keys(d)) {
				if slices.Contains(Partial[k], dk) {
					ops = append(ops, configedit.Op{Path: []string{k, dk}, Value: d[dk]})
				} else {
					skipped = append(skipped, k+"."+dk)
				}
			}
		case slices.Contains(Named, k):
			entries, _ := v.(map[string]any)
			for _, name := range slices.Sorted(maps.Keys(entries)) {
				ev := entries[name]
				if ev == nil {
					ev = map[string]any{}
				}
				ops = append(ops, configedit.Op{Path: []string{k, name}, Value: ev})
			}
		case v != nil:
			ops = append(ops, configedit.Op{Path: []string{k}, Value: v})
		}
	}
	return ops, skipped, nil
}

// Edit applies ops to a tenant's settings document and checks the result: on its own
// (Check), and composed over base (Compose). The error is a *configedit.ValidationError
// when the result would not load.
func Edit(base, doc []byte, ops []configedit.Op) ([]byte, config.Config, error) {
	for _, op := range ops {
		if len(op.Path) > 0 && !slices.Contains(Sections, op.Path[0]) && configedit.Renamed[op.Path[0]] == "" {
			return nil, config.Config{}, &configedit.ValidationError{Problems: []string{
				fmt.Sprintf("%s is the machine's setting, not a tenant's: a tenant sets %s", strings.Join(op.Path, "."), strings.Join(Sections, ", "))}}
		}
	}
	out, err := configedit.Edit(doc, ops)
	if err != nil {
		return nil, config.Config{}, err
	}
	// A section an unset left empty goes, so the document says only what it sets.
	if m, err := tree(out); err == nil {
		var empty []configedit.Op
		for k, v := range m {
			if sub, ok := v.(map[string]any); ok && len(sub) == 0 {
				empty = append(empty, configedit.Op{Path: []string{k}, Unset: true})
			}
		}
		if len(empty) > 0 {
			if out, err = configedit.Edit(out, empty); err != nil {
				return nil, config.Config{}, err
			}
		}
	}
	if len(bytes.TrimSpace(out)) == 0 || string(bytes.TrimSpace(out)) == "{}" {
		out = nil
	}
	cfg, err := Compose(base, out)
	if err != nil {
		return nil, config.Config{}, &configedit.ValidationError{Problems: configedit.Problems(err)}
	}
	return out, cfg, nil
}

// Graft is machine with a tenant's sections taken from tenant: the machine's own settings
// (where it listens, its cluster) stay, and everything a tenant sets is the tenant's.
func Graft(machine, tenant config.Config) config.Config {
	out := machine
	out.Defaults, out.Repos, out.Groups, out.Models = tenant.Defaults, tenant.Repos, tenant.Groups, tenant.Models
	out.KeepGoing, out.Desk = tenant.KeepGoing, tenant.Desk
	out.Daemon.Budget, out.Daemon.BudgetCap = tenant.Daemon.Budget, tenant.Daemon.BudgetCap
	out.Cluster.PrimaryWorker = tenant.Cluster.PrimaryWorker
	return out
}

// Entries names what a settings document sets, one line per entry: defaults, each repo
// (repos.api), each group, and so on, sorted.
func Entries(doc []byte) []string {
	m, err := tree(doc)
	if err != nil {
		return nil
	}
	var out []string
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok && (slices.Contains(Named, k) || Partial[k] != nil) {
			for name := range sub {
				out = append(out, k+"."+name)
			}
			continue
		}
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
