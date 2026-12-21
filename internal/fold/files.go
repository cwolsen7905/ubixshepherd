package fold

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ubixsys/ubixshepherd/internal/git"
	"github.com/ubixsys/ubixshepherd/internal/store"
)

// Reading a repo's files (docs/repo-files.md): a directory's entries and a file's text,
// read-only, from git's objects at one commit. Nothing is read from the disk's checkout,
// so a symlink is an entry like any other and is never followed, and nothing outside the
// repo's tree can be named.

// MaxFileText is the largest file read returns the text of. A bigger one is answered
// too_large with its size. It leaves room under a link reply (api.MaxReplyBody) for
// worst-case Go JSON escaping and response metadata when read through a controller.
const MaxFileText = 160 << 10

// ErrNoFile is a path or ref that is not there.
var ErrNoFile = errors.New("not found")

// File kinds, as FileEntry.Kind says them.
const (
	FileDir       = "dir"
	FileText      = "file"
	FileSymlink   = "symlink"
	FileSubmodule = "submodule"
)

// FileEntry is one entry of a directory.
type FileEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	// Size is a file's or symlink's size in bytes; a directory has none.
	Size       int64 `json:"size,omitempty"`
	Executable bool  `json:"executable,omitempty"`
}

// FileSource is where a read looks: a directory git runs in, the ref asked for (or the
// default), and the commit it named when read.
type FileSource struct {
	Dir    string `json:"-"`
	Lane   string `json:"lane,omitempty"`
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
}

// FileList is a directory's entries: directories first, then by name.
type FileList struct {
	FileSource
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

// FileRead is one file. Text is set only for a text file of at most MaxFileText bytes;
// Binary or TooLarge says why it is not.
type FileRead struct {
	FileSource
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	Executable bool   `json:"executable,omitempty"`
	Binary     bool   `json:"binary,omitempty"`
	TooLarge   bool   `json:"too_large,omitempty"`
	Text       string `json:"text"`
	// A windowed read (ReadFileWindow) says which lines Text holds: From to To, of the
	// file's Lines, with More when lines follow, and Cut when its one line was cut short.
	From  int  `json:"from,omitempty"`
	To    int  `json:"to,omitempty"`
	Lines int  `json:"lines,omitempty"`
	More  bool `json:"more,omitempty"`
	Cut   bool `json:"cut,omitempty"`
}

// CleanFilePath is a path given to a read, made repo-relative and clean: "" is the
// repo's root. It refuses an absolute path, a drive letter, a backslash, a NUL, and any
// ".." component, rather than cleaning one away.
func CleanFilePath(p string) (string, error) {
	switch {
	case strings.ContainsAny(p, "\x00\\"):
		return "", refuse("a path has no backslash or NUL: use / between directories")
	case strings.HasPrefix(p, "/"), len(p) >= 2 && p[1] == ':':
		return "", refuse("%s is absolute: give a path relative to the repo's root", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", refuse("%s leaves the repo: a path has no .. in it", p)
		}
	}
	c := path.Clean(p)
	if c == "." {
		return "", nil
	}
	return c, nil
}

// refShape is a ref a read takes: a branch, remote branch, tag or commit id, by name.
var refShape = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/+-]*$`)

// CheckFileRef refuses a ref that is not plainly a name: one with "..", "@{", "~", "^",
// ":", a space, or a leading "-", or longer than 255 characters. "" is the default.
func CheckFileRef(ref string) error {
	if ref == "" {
		return nil
	}
	if len(ref) > 255 || !refShape.MatchString(ref) || strings.Contains(ref, "..") || strings.Contains(ref, "//") ||
		strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") || strings.HasSuffix(ref, ".lock") {
		return refuse("%q is not a ref this reads: name a branch, tag or commit", ref)
	}
	return nil
}

// FilesAt is the source a read of repo looks at: the lane's worktree at ref (default its
// HEAD) when lane is set, else the repo at ref (default the base branch as of the last
// fetch: origin/<base>, else the local <base>). It does not fetch.
func FilesAt(ctx context.Context, repo store.Repo, lane *store.Lane, ref, base string) (FileSource, error) {
	if err := CheckFileRef(ref); err != nil {
		return FileSource{}, err
	}
	src := FileSource{Dir: repo.Path, Ref: ref}
	if lane != nil {
		if lane.RepoID != repo.ID {
			return FileSource{}, fmt.Errorf("%w: no lane %s in %s", ErrNoFile, lane.Name, repo.Name)
		}
		if lane.State != store.LaneOpen {
			return FileSource{}, refuse("lane %s is %s: it has no worktree to read", lane.Name, lane.State)
		}
		if fi, err := os.Stat(lane.Worktree); err != nil || !fi.IsDir() {
			return FileSource{}, refuse("lane %s has no worktree on disk", lane.Name)
		}
		src.Dir, src.Lane = lane.Worktree, lane.Name
		if src.Ref == "" {
			src.Ref = "HEAD"
		}
	}
	if fi, err := os.Stat(src.Dir); err != nil || !fi.IsDir() {
		return FileSource{}, refuse("%s is not on disk", repo.Name)
	}
	if src.Ref == "" {
		switch {
		case base == "":
			return FileSource{}, refuse("%s has no base branch: pass a ref", repo.Name)
		case git.RefExists(ctx, src.Dir, "refs/remotes/origin/"+base):
			src.Ref = "origin/" + base
		case git.RefExists(ctx, src.Dir, "refs/heads/"+base):
			src.Ref = base
		default:
			return FileSource{}, refuse("%s has no branch %s, here or on origin: pass a ref, or set base_branch in its profile", repo.Name, base)
		}
	}
	commit, err := git.Run(ctx, src.Dir, "rev-parse", "--verify", "--quiet", src.Ref+"^{commit}")
	if err != nil || commit == "" {
		return FileSource{}, fmt.Errorf("%w: no commit %s in %s", ErrNoFile, src.Ref, repo.Name)
	}
	src.Commit = commit
	return src, nil
}

// treeEntries lists the tree at rev:dir ("" the root), by git's own path lookup, which
// follows no symlink, with each entry's object id.
func treeEntries(ctx context.Context, src FileSource, dir string) ([]FileEntry, map[string]string, error) {
	raw, err := git.Run(ctx, src.Dir, "ls-tree", "-z", "--long", src.Commit+":"+dir)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: no directory %s at %s", ErrNoFile, shown(dir), src.Ref)
	}
	var out []FileEntry
	ids := map[string]string{}
	for _, rec := range strings.Split(raw, "\x00") {
		// "<mode> <type> <object> <size>\t<name>"; -z keeps the name unquoted.
		meta, name, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) < 4 || name == "" {
			continue
		}
		e := FileEntry{Name: name, Path: joinPath(dir, name)}
		switch mode := f[0]; {
		case f[1] == "tree":
			e.Kind = FileDir
		case f[1] == "commit":
			e.Kind = FileSubmodule
		case mode == "120000":
			e.Kind = FileSymlink
		default:
			e.Kind, e.Executable = FileText, mode == "100755"
		}
		if e.Kind == FileText || e.Kind == FileSymlink {
			e.Size, _ = strconv.ParseInt(f[3], 10, 64)
		}
		out = append(out, e)
		ids[name] = f[2]
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Kind == FileDir) != (out[j].Kind == FileDir) {
			return out[i].Kind == FileDir
		}
		return out[i].Name < out[j].Name
	})
	return out, ids, nil
}

// entryAt is the entry p names, looked up in its parent directory, and its object id.
func entryAt(ctx context.Context, src FileSource, p string) (FileEntry, string, error) {
	parent, name := path.Split(p)
	es, ids, err := treeEntries(ctx, src, strings.TrimSuffix(parent, "/"))
	if err == nil {
		for _, e := range es {
			if e.Name == name {
				return e, ids[name], nil
			}
		}
	}
	return FileEntry{}, "", fmt.Errorf("%w: no %s at %s", ErrNoFile, p, src.Ref)
}

// ListFiles lists the directory p ("" the root) at src.
func ListFiles(ctx context.Context, src FileSource, p string) (FileList, error) {
	p, err := CleanFilePath(p)
	if err != nil {
		return FileList{}, err
	}
	if p != "" {
		e, _, err := entryAt(ctx, src, p)
		if err != nil {
			return FileList{}, err
		}
		if e.Kind != FileDir {
			return FileList{}, refuse("%s is a %s, not a directory: read it with repo cat", p, kindWord(e.Kind))
		}
	}
	es, _, err := treeEntries(ctx, src, p)
	if err != nil {
		return FileList{}, err
	}
	if es == nil {
		es = []FileEntry{}
	}
	return FileList{FileSource: src, Path: p, Entries: es}, nil
}

// ReadFile reads the file p at src: its text when it is UTF-8 with no NUL and at most
// MaxFileText bytes. A symlink is not followed, nor a submodule entered.
func ReadFile(ctx context.Context, src FileSource, p string) (FileRead, error) {
	p, err := CleanFilePath(p)
	if err != nil {
		return FileRead{}, err
	}
	if p == "" {
		return FileRead{}, refuse("name a file: the repo's root is a directory")
	}
	e, obj, err := entryAt(ctx, src, p)
	if err != nil {
		return FileRead{}, err
	}
	if e.Kind != FileText {
		return FileRead{}, refuse("%s is a %s, not a file Shepherd reads", p, kindWord(e.Kind))
	}
	out := FileRead{FileSource: src, Path: p, Size: e.Size, Executable: e.Executable}
	if e.Size > MaxFileText {
		out.TooLarge = true
		return out, nil
	}
	b, over, err := git.Output(ctx, src.Dir, MaxFileText, "cat-file", "blob", obj)
	switch {
	case err != nil:
		return FileRead{}, err
	case over:
		out.TooLarge = true
		return out, nil
	case bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b):
		out.Binary = true
		return out, nil
	}
	out.Text = string(b)
	return out, nil
}

func kindWord(k string) string {
	switch k {
	case FileDir:
		return "directory"
	case FileSymlink:
		return "symlink (not followed)"
	case FileSubmodule:
		return "submodule (not entered)"
	}
	return k
}

func joinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func shown(dir string) string {
	if dir == "" {
		return "/"
	}
	return dir
}
