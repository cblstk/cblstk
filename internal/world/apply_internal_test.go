package world

import (
	"bufio"
	"crypto/sha512"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// anUpdate is an update that adds, replaces, keeps and removes, a world for
// it, and what that is afterwards.
func anUpdate(t *testing.T) (have map[string]string, content func() io.Reader, want map[string]string) {
	t.Helper()
	sum := func(s string) string { return fmt.Sprintf("%x", sha512.Sum512([]byte(s))) }
	u := Update{Version: "newversi", Changes: []Change{
		{Path: newPath(t, "a"), Sum: sum("new a"), Size: 5, Known: []string{sum("old a")}, Only: true},
		{Path: newPath(t, "b"), Sum: sum("new b"), Size: 5, Known: []string{sum("old b")}, Only: true},
		{Path: newPath(t, "mods/n-2.jar"), Sum: sum("new n"), Size: 5},
		{Path: newPath(t, "mods/n-1.jar"), Known: []string{sum("old n")}},
		{Path: newPath(t, "gone"), Known: []string{sum("old g")}},
	}}
	have = map[string]string{"a": "old a", "b": "mine", "mods/n-1.jar": "old n", "gone": "old g", "own": "own"}
	want = map[string]string{"a": "new a", "b": "new b", "b.old": "mine", "mods/n-2.jar": "new n", "own": "own", ModpackMarker: "newversi"}
	return have, func() io.Reader {
		r, err := u.Content(strings.NewReader("new anew bnew n"))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}, want
}

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		at := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
}

func got(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(name string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(name)
		rel, _ := filepath.Rel(dir, name)
		files[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestApplyFinishesWhatWasCutShort kills an update after each of its steps,
// and does it again.
func TestApplyFinishesWhatWasCutShort(t *testing.T) {
	const parts, gone = 3, 2
	for step := 0; step <= parts+gone; step++ {
		from := []string{"", "oldversi"}[step%2]
		for _, linked := range []bool{false, true} { // cut between keeping a file and replacing it
			t.Run(fmt.Sprintf("after %d, linked %t", step, linked), func(t *testing.T) {
				have, content, want := anUpdate(t)
				root, dir := testRoot(t)
				if from != "" {
					have[ModpackMarker] = from
				}
				put(t, dir, have)
				w := files{world: root, lim: requestLimits}
				r := bufio.NewReader(content())
				u, err := readUpdate(r)
				if err != nil {
					t.Fatal(err)
				}
				a := applier{files: w, put: map[string]bool{}}
				if err := a.prepare(r, u); err != nil {
					t.Fatal(err)
				}
				if len(a.parts) != parts || len(a.gone) != gone {
					t.Fatalf("%d files to put and %d to remove, want %d and %d", len(a.parts), len(a.gone), parts, gone)
				}
				cut := a
				cut.parts, cut.gone = a.parts[:min(step, parts)], a.gone[:max(step-parts, 0)]
				if err := cut.finish(u.Version); err != nil {
					t.Fatal(err)
				}
				if mark := nodeapi.ParsePackMark(got(t, dir)[ModpackMarker]); mark != (nodeapi.PackMark{Version: from, Next: "newversi"}) {
					t.Errorf("cut short, the world says %+v, want that %q is being changed", mark, from)
				}
				if linked && step < parts && a.parts[step].keep {
					if err := a.keep(a.parts[step]); err != nil {
						t.Fatal(err)
					}
				}

				cut = applier{files: w}
				if err := cut.finish(u.Version); err != nil { // the same again, cut short at once
					t.Fatal(err)
				}
				if mark := nodeapi.ParsePackMark(got(t, dir)[ModpackMarker]); mark.Version != from {
					t.Errorf("cut short twice, the world says %+v, want still from %q", mark, from)
				}
				if err := do(root, Request{Op: OpApply}, content(), nil, requestLimits); err != nil {
					t.Fatal(err)
				}

				if now := got(t, dir); !maps.Equal(now, want) {
					t.Errorf("the world has %q, want %q", now, want)
				}
			})
		}
	}
}

// atEnd reads r, and calls do once that ends: what is prepared is about to
// take its place.
type atEnd struct {
	r  io.Reader
	do func()
}

func (a *atEnd) Read(b []byte) (int, error) {
	n, err := a.r.Read(b)
	if errors.Is(err, io.EOF) && a.do != nil {
		a.do()
		a.do = nil
	}
	return n, err
}

// TestApplyFailsAmongTheFiles is a file that can't take its place, or go: the
// world says that it is half done, and the same again does the rest.
func TestApplyFailsAmongTheFiles(t *testing.T) {
	for _, name := range []string{"mods/n-2.jar", "gone"} {
		have, content, want := anUpdate(t)
		have[ModpackMarker] = "oldversi"
		root, dir := testRoot(t)
		put(t, dir, have)
		inTheWay := func() { // a mod makes a folder there
			if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
				t.Error(err)
			}
			put(t, dir, map[string]string{name + "/x": "x"})
		}
		if err := do(root, Request{Op: OpApply}, &atEnd{r: content(), do: inTheWay}, nil, requestLimits); err == nil {
			t.Errorf("%s: the update works with a folder in its place", name)
		}
		now := got(t, dir)
		if mark := now[ModpackMarker]; mark != "oldversi newversi" {
			t.Errorf("%s: the world says %q, want that it is being changed", name, mark)
		}
		for file := range now {
			if strings.HasSuffix(file, PartSuffix) {
				t.Errorf("%s: %s is left", name, file)
			}
		}
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if err := do(root, Request{Op: OpApply}, content(), nil, requestLimits); err != nil {
			t.Fatal(err)
		}
		if now := got(t, dir); !maps.Equal(now, want) {
			t.Errorf("%s, once it is out of the way: the world has %q, want %q", name, now, want)
		}
	}
}

// TestApplyChangesNothingOnAFullDisk also when it fills up on the way.
func TestApplyChangesNothingOnAFullDisk(t *testing.T) {
	for _, enough := range []int{0, 1, 3} {
		have, content, _ := anUpdate(t)
		root, dir := testRoot(t)
		put(t, dir, have)
		looks := 0
		lim := fileLimits{minFree: 5, freeEvery: 1, free: func(*os.Root) (uint64, error) {
			if looks++; looks > enough {
				return 4, nil
			}
			return 5, nil
		}}
		slow := &smallReader{content()}
		if err := do(root, Request{Op: OpApply}, slow, nil, lim); !errors.Is(err, nodeapi.ErrNoSpace) {
			t.Errorf("full after %d looks: %v, want ErrNoSpace", enough, err)
		}
		if now := got(t, dir); !maps.Equal(now, have) {
			t.Errorf("full after %d looks: the world has %q, want it as it was", enough, now)
		}
	}
}

// smallReader reads a few bytes at a time.
type smallReader struct{ r io.Reader }

func (s *smallReader) Read(b []byte) (int, error) { return s.r.Read(b[:min(len(b), 600)]) }

// TestKeepGivesUp once a hundred names are taken.
func TestKeepGivesUp(t *testing.T) {
	root, dir := testRoot(t)
	taken := map[string]string{"a": "mine", "a.old": "x"}
	for n := 2; n <= maxOlds; n++ {
		taken[fmt.Sprintf("a.old%d", n)] = "x"
	}
	put(t, dir, taken)
	a := applier{files: files{world: root}}
	if err := a.keep(part{at: newPath(t, "a"), keep: true}); !errors.Is(err, nodeapi.ErrFileExists) {
		t.Errorf("keep: %v, want ErrFileExists", err)
	}
	if err := os.Remove(filepath.Join(dir, "a.old99")); err != nil {
		t.Fatal(err)
	}
	if err := a.keep(part{at: newPath(t, "a"), keep: true}); err != nil {
		t.Errorf("keep, with a name left: %v", err)
	}
}
