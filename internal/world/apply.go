package world

import (
	"bufio"
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const (
	// maxUpdate caps an Update as it is sent: the two versions of a pack
	// name at most 2 × 20 MiB of paths, and a hash or two for each.
	maxUpdate = 64 << 20
	// maxMark is more bytes than a marker has: two IDs of Modrinth.
	maxMark = 128
	// maxOlds is how many files that an update found changed are kept beside
	// the pack's own.
	maxOlds   = 99
	oldSuffix = ".old"
)

// ownersFiles are what a server's owner sets: a modpack has them for a new
// server only.
var ownersFiles = append([]string{"server.properties", "eula.txt"}, serverLists...)

// Update is what OpApply does: it brings a world from one version of its
// modpack to Version, which is then in its ModpackMarker.
type Update struct {
	Version string
	Changes []Change
}

// Change is what an update does to one file: it puts another there, or
// removes it.
type Change struct {
	Path nodeapi.FilePath
	// Sum is the SHA-512 of the new file, in lower-case hex, and Size its
	// bytes. A file that is removed has none.
	Sum  string `json:",omitzero"`
	Size int64  `json:",omitzero"`
	// Known are the SHA-512s that a file at Path has if nobody changed it.
	// One that has none of them is somebody's own: it is not removed, and
	// kept beside the new one.
	Known []string `json:",omitzero"`
	// Aside keeps a file that is removed, under another name beside it.
	Aside bool `json:",omitzero"`
	// Only puts the file there only in place of another: without one, the
	// owner removed it.
	Only bool `json:",omitzero"`
	// Switched says that it may be switched off. Then it stays so.
	Switched bool `json:",omitzero"`
}

// Content is u as OpApply reads it: u itself, then files, which are the new
// files of its changes, one after the other.
func (u Update) Content(files io.Reader) (io.Reader, error) {
	list, err := json.Marshal(u)
	if err != nil {
		return nil, err
	}
	return io.MultiReader(strings.NewReader(strconv.Itoa(len(list))+"\n"), bytes.NewReader(list), files), nil
}

// readUpdate reads what Content wrote, up to the files.
func readUpdate(r *bufio.Reader) (Update, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return Update{}, fmt.Errorf("update: %w", err)
	}
	size, err := strconv.ParseUint(strings.TrimSuffix(string(line), "\n"), 10, 63)
	if err != nil || size > maxUpdate {
		return Update{}, fmt.Errorf("update: a list of %q bytes", line)
	}
	list := make([]byte, size)
	if _, err := io.ReadFull(r, list); err != nil {
		return Update{}, fmt.Errorf("update: %w", err)
	}
	var u Update
	if err := json.Unmarshal(list, &u); err != nil {
		return Update{}, fmt.Errorf("update: %w", err)
	}
	return u, u.check()
}

// check refuses what no update may change, and sizes that can't be.
func (u Update) check() error {
	if u.Version == "" || len(u.Version) >= maxMark/2 || strings.ContainsAny(u.Version, " \n") {
		return fmt.Errorf("update: to version %q", u.Version)
	}
	for _, c := range u.Changes {
		if c.Path.IsRoot() || ReservedPath(c.Path) {
			return fmt.Errorf("%w: %q is cblstk's own", nodeapi.ErrInvalidFilePath, c.Path)
		}
		if c.Size < 0 {
			return fmt.Errorf("update: %s has %d bytes", c.Path, c.Size)
		}
	}
	return nil
}

// apply does the Update that content holds. Every new file is written beside
// its place first, so that until all of them are there, nothing changes.
// Then they take their places, and only then what is replaced elsewhere goes.
// The marker says so from before the first of them until after the last. Doing
// the same again finishes what was cut short.
func (w files) apply(content io.Reader) error {
	if err := w.room(); err != nil {
		return err
	}
	w.lim.bytes = nodeapi.MaxPackSize + maxUpdate
	r := bufio.NewReader(&guardedReader{r: content, files: w})
	u, err := readUpdate(r)
	if err != nil {
		return err
	}
	a := applier{files: w, worlds: worldsOf(u), put: map[string]bool{}}
	err = a.prepare(r, u)
	if err == nil {
		err = a.finish(u.Version)
	}
	if err != nil {
		a.undo()
		return diskFull(err)
	}
	return w.mark(nodeapi.PackMark{Version: u.Version})
}

func (w files) mark(m nodeapi.PackMark) error {
	return CopyFile(w.world, ModpackMarker, 0o644, time.Now(), strings.NewReader(m.String()))
}

// marked returns the version that the world is of. What can't be read, or is
// too long for one, is as good as no marker.
func (w files) marked() string {
	at, err := nodeapi.ParseFilePath(ModpackMarker)
	if err != nil {
		return ""
	}
	f, _, err := w.openFile(at)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	text, err := io.ReadAll(io.LimitReader(f, maxMark+1))
	if err != nil || len(text) > maxMark {
		return ""
	}
	return nodeapi.ParsePackMark(string(text)).Version
}

// worldsOf are the folders that u's pack has Minecraft worlds in.
func worldsOf(u Update) []string {
	var list []string
	for _, c := range u.Changes {
		if c.Path.Name() == levelFile {
			list = append(list, rootName(c.Path.Dir()))
		}
	}
	return list
}

// applier is an Update that is being done.
type applier struct {
	files
	worlds  []string // the pack's, which are the owner's once the server is made
	folders []nodeapi.FilePath
	parts   []part
	gone    []part
	put     map[string]bool // the paths that have, or get, their new file
}

// part is a file that goes, or a new one that is written beside its place.
type part struct {
	at   nodeapi.FilePath
	keep bool // what is there keeps another name
}

// prepare works out what u's changes come to, and writes their new files,
// which r has, beside their places.
func (a *applier) prepare(r io.Reader, u Update) error {
	for _, c := range u.Changes {
		sum := sha512.New()
		content := io.TeeReader(io.LimitReader(r, c.Size), sum)
		if err := a.change(c, content); err != nil {
			return fmt.Errorf("%s: %w", c.Path, err)
		}
		if _, err := io.Copy(io.Discard, content); err != nil { // what was not needed
			return err
		}
		if c.Sum != "" && hex.EncodeToString(sum.Sum(nil)) != c.Sum {
			return fmt.Errorf("%s: its content is not the pack's", c.Path)
		}
	}
	if _, err := io.ReadFull(r, make([]byte, 1)); !errors.Is(err, io.EOF) {
		return errors.Join(errors.New("update: it does not end with its files"), err)
	}
	return nil
}

func (a *applier) change(c Change, content io.Reader) error {
	if a.owners(c.Path) {
		return nil
	}
	at, have, err := a.find(c)
	if err != nil {
		return err
	}
	if c.Sum == "" {
		if slices.Contains(c.Known, have) {
			a.gone = append(a.gone, part{at: at, keep: c.Aside})
		}
		return nil
	}
	a.put[at.String()] = true
	if have == c.Sum || have == "" && c.Only {
		return nil
	}
	return a.write(at, have != "" && !slices.Contains(c.Known, have), content)
}

// owners reports whether p is the owner's, whatever the pack says it had
// there.
func (a *applier) owners(p nodeapi.FilePath) bool {
	return slices.Contains(ownersFiles, p.String()) || a.inWorld(p, a.worlds...)
}

// find returns where c's file is, or goes, and the SHA-512 of what is there,
// "" for nothing. To remove a file, what is no file is nothing.
func (a *applier) find(c Change) (at nodeapi.FilePath, sum string, err error) {
	if sum, err = a.sumOf(c.Path); err == nil && sum == "" && c.Switched {
		off, err := c.Path.Dir().Join(nodeapi.SwitchName(c.Path.Name(), true))
		if err != nil {
			return c.Path, "", err
		}
		if sum, err := a.sumOf(off); err != nil || sum != "" {
			return off, sum, err
		}
	}
	if c.Sum == "" && isNoFile(err) {
		return c.Path, "", nil
	}
	return c.Path, sum, err
}

// isNoFile reports whether err means that something else is where a file was
// looked for.
func isNoFile(err error) bool {
	return errors.Is(err, nodeapi.ErrNotFile) || errors.Is(err, nodeapi.ErrNotFolder)
}

func (a *applier) sumOf(p nodeapi.FilePath) (string, error) {
	h := sha512.New()
	_, err := a.hash(p, h)
	if errors.Is(err, nodeapi.ErrNoFile) {
		return "", nil
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

// write writes content beside at, in folders that are made if missing.
func (a *applier) write(at nodeapi.FilePath, keep bool, content io.Reader) error {
	if err := a.makeFolder(at.Dir()); err != nil {
		return err
	}
	perm := fs.FileMode(0o644)
	if info, err := a.stat(at); err == nil {
		perm = info.Mode().Perm()
	}
	name := at.String() + PartSuffix
	if err := a.world.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	a.parts = append(a.parts, part{at: at, keep: keep})
	return writePart(a.world, name, perm, content)
}

func (a *applier) makeFolder(p nodeapi.FilePath) error {
	err := a.folder(p)
	if !errors.Is(err, nodeapi.ErrNoFile) {
		return err
	}
	if err := a.makeFolder(p.Dir()); err != nil {
		return err
	}
	a.folders = append(a.folders, p)
	return a.makeDir(p)
}

// undo removes what prepare wrote and finish did not use. What it can't
// remove does no harm: the next update writes over it.
func (a *applier) undo() {
	for _, p := range a.parts {
		_ = a.world.Remove(p.at.String() + PartSuffix)
	}
	for _, dir := range slices.Backward(a.folders) {
		_ = a.world.Remove(dir.String())
	}
}

// finish gives the new files their places, then removes what goes. From here
// on the world is neither the old version nor version, and says so.
func (a *applier) finish(version string) error {
	if err := a.mark(nodeapi.PackMark{Version: a.marked(), Next: version}); err != nil {
		return err
	}
	for _, p := range a.parts {
		if err := a.place(p); err != nil {
			return err
		}
	}
	for _, p := range a.gone {
		if a.put[p.at.String()] {
			continue
		}
		if err := a.drop(p); err != nil {
			return err
		}
	}
	return nil
}

func (a *applier) place(p part) error {
	if err := a.keep(p); err != nil {
		return err
	}
	return a.world.Rename(p.at.String()+PartSuffix, p.at.String())
}

func (a *applier) drop(p part) error {
	if err := a.keep(p); err != nil {
		return err
	}
	return a.world.Remove(p.at.String())
}

// keep gives the file at p's place another name beside it, if p says so. It
// stays by that name once p's own is another file's, or gone.
func (a *applier) keep(p part) error {
	if !p.keep {
		return nil
	}
	name := p.at.String()
	info, err := a.world.Lstat(name)
	if err != nil {
		return err
	}
	for n := 1; n <= maxOlds; n++ {
		old := name + oldSuffix
		if n > 1 {
			old += strconv.Itoa(n)
		}
		err := a.world.Link(name, old)
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		// From an update that was cut short, it has that name already.
		if there, err := a.world.Lstat(old); err == nil && os.SameFile(info, there) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s%s%d", nodeapi.ErrFileExists, name, oldSuffix, maxOlds)
}
