package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/ubixsys/ubixshepherd/internal/api"
)

// runSettings shows the tenant's own settings and imports them from a config.yaml
// (docs/tenant-settings.md). The file is read here and sent to the daemon, which decides
// what it writes: an import is always shown first, and one that gives agents more power
// is written only with --confirm.
func runSettings(ctx context.Context, env Env, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	sub, rest := args[0], args[1:]
	fs := flags("settings "+sub, env)
	dry := fs.Bool("dry-run", false, "import only: show what would be written, and write nothing")
	confirm := fs.Bool("confirm", false, "import only: write it even though it gives agents more power (the lines marked risky)")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, rest)
	if err != nil {
		return err
	}
	switch {
	case sub == "show" && len(pos) == 0 && !*dry && !*confirm:
	case sub == "import" && len(pos) == 1:
	default:
		return errUsage
	}
	c, err := dial(ctx, env)
	if err != nil {
		return err
	}
	w := env.Stdout
	if sub == "show" {
		doc, err := c.TenantSettings(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(env, doc)
		}
		fmt.Fprintf(w, "Tenant %s, settings version %d", doc.Tenant, doc.Version)
		if doc.Updated != nil {
			fmt.Fprintf(w, ", saved %s by %s", doc.Updated.Local().Format("2006-01-02 15:04"), doc.UpdatedBy)
		}
		fmt.Fprintln(w)
		if doc.File != "" {
			fmt.Fprintf(w, "Over the config file %s: a value set here wins over the file's, key by key.\n", doc.File)
		}
		for _, p := range doc.Invalid {
			fmt.Fprintf(w, "Not in force: %s\n", p)
		}
		paths := slices.Sorted(maps.Keys(doc.Origins))
		if len(paths) == 0 {
			fmt.Fprintln(w, "Nothing is set: every value has its default.")
			return nil
		}
		for _, p := range paths {
			fmt.Fprintf(w, "  %-6s %s\n", doc.Origins[p], p)
		}
		return nil
	}
	b, err := os.ReadFile(pos[0])
	if err != nil {
		return err
	}
	shown, err := c.ImportSettings(ctx, api.SettingsImport{YAML: string(b), DryRun: true})
	if err != nil {
		return err
	}
	if *dry || !shown.Changed {
		if *asJSON {
			return printJSON(env, shown)
		}
		printImport(env, shown, pos[0])
		if !shown.Changed {
			fmt.Fprintln(w, "The tenant's settings already hold all of it: nothing to write.")
		} else {
			fmt.Fprintln(w, "Dry run: nothing was written.")
		}
		return nil
	}
	if len(shown.Risky) > 0 && !*confirm {
		printImport(env, shown, pos[0])
		return errors.New("this import gives agents more power (the lines marked risky): run it again with --confirm to write it")
	}
	var risky []string
	for _, r := range shown.Risky {
		risky = append(risky, r.Path)
	}
	done, err := c.ImportSettings(ctx, api.SettingsImport{YAML: string(b), ETag: shown.ETag, Confirm: risky})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(env, done)
	}
	printImport(env, done, pos[0])
	fmt.Fprintf(w, "Written: settings are at %s.", done.ETag)
	if done.Applied {
		fmt.Fprint(w, " The daemon runs on them now.")
	}
	fmt.Fprintln(w)
	if done.ApplyError != "" {
		return fmt.Errorf("the settings were written, but the daemon did not put them in force: %s", done.ApplyError)
	}
	return nil
}

func printImport(env Env, out api.SettingsImported, path string) {
	w := env.Stdout
	fmt.Fprintf(w, "From %s, %s:\n", path, plural(len(out.Entries), "entry", "entries"))
	for _, e := range out.Entries {
		fmt.Fprintf(w, "  %s\n", e)
	}
	if len(out.Skipped) > 0 {
		fmt.Fprintf(w, "Left to the machine's config file: %s\n", strings.Join(out.Skipped, ", "))
	}
	if out.Diff != "" {
		fmt.Fprintln(w, "Change to the tenant's settings:")
		fmt.Fprint(w, out.Diff)
		if !strings.HasSuffix(out.Diff, "\n") {
			fmt.Fprintln(w)
		}
	}
	for _, r := range out.Risky {
		fmt.Fprintf(w, "risky: %s %s to %s: %s\n", r.Path, r.From, r.To, r.Why)
	}
}
