package world

import (
	"cmp"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// Op is what a Request does.
type Op string

// The ops of a Request.
const (
	OpList    Op = "list"   // the folder Path, as a nodeapi.FileList in JSON
	OpSums    Op = "sums"   // the files in the folder Path, as []nodeapi.FileSum in JSON
	OpRead    Op = "read"   // the file Path
	OpWrite   Op = "write"  // the file Path, by Rule
	OpMakeDir Op = "mkdir"  // the folder Path
	OpMove    Op = "move"   // Path to To, which must be free
	OpRemove  Op = "remove" // Path, with all a folder holds
	OpApply   Op = "apply"  // the Update in the content, all of it or, until its files are there, nothing
)

// Request is one thing to do with the files of a world.
type Request struct {
	Op   Op
	Path nodeapi.FilePath
	To   nodeapi.FilePath  `json:",omitzero"`
	Rule nodeapi.WriteRule `json:",omitzero"`
	// Running says the server runs: what it holds in memory, or writes
	// itself, is then not changed.
	Running bool `json:",omitzero"`
}

// Writes reports whether r takes content.
func (r Request) Writes() bool { return r.Op == OpWrite || r.Op == OpApply }

// Reads reports whether r only looks at the world.
func (r Request) Reads() bool { return r.Op == OpList || r.Op == OpSums || r.Op == OpRead }

// fileLimits bound what one Request may read or write.
type fileLimits struct {
	entries   int    // in one list
	bytes     int64  // of one written file
	minFree   uint64 // bytes a write leaves free on the world's filesystem
	freeEvery int64  // bytes written between two looks at the free space
	free      func(*os.Root) (uint64, error)
}

var requestLimits = fileLimits{entries: 5000, bytes: 1 << 30, minFree: 1 << 30, freeEvery: 64 << 20, free: freeSpace}

// serverLists are the files in a server's folder that Minecraft keeps in
// memory and writes over.
var serverLists = []string{"ops.json", "whitelist.json", "banned-players.json", "banned-ips.json", "usercache.json"}

const (
	levelFile = "level.dat" // what makes a folder a Minecraft world
	dataPacks = "datapacks" // the one folder in it that a server only reads
)

// Do does what req asks in world. content is what a write writes, or an
// Update, of which nothing is read before that is known to be allowed; open
// gets the size of what a list or a read returns, and says where it goes.
//
// No link is followed and nothing but folders and regular files is opened:
// a link can only be moved or removed. The names cblstk itself uses are
// neither listed nor touched. A written file takes its name only once it is
// whole. The errors are nodeapi's.
func Do(world *os.Root, req Request, content io.Reader, open nodeapi.FileSink) error {
	return do(world, req, content, open, requestLimits)
}

func do(world *os.Root, req Request, content io.Reader, open nodeapi.FileSink, lim fileLimits) error {
	w := files{world: world, lim: lim}
	if err := w.allowed(req); err != nil {
		return err
	}
	if req.Reads() {
		return w.look(req, open)
	}
	switch req.Op {
	case OpWrite:
		return w.write(req.Path, req.Rule, content)
	case OpMakeDir:
		return w.makeDir(req.Path)
	case OpMove:
		return w.move(req.Path, req.To)
	case OpRemove:
		return w.remove(req.Path)
	case OpApply:
		return w.apply(content)
	}
	return fmt.Errorf("unknown file request %q", req.Op)
}

// files is a world whose files requests are about.
type files struct {
	world *os.Root
	lim   fileLimits
}

// look does what req asks, one that Reads.
func (w files) look(req Request, open nodeapi.FileSink) error {
	switch req.Op {
	case OpList:
		l, err := w.list(req.Path)
		return sendJSON(open, l, err)
	case OpSums:
		l, err := w.sums(req.Path)
		return sendJSON(open, l, err)
	default:
		return w.read(req.Path, open)
	}
}

// allowed refuses req for the names in it, and for what a running server
// uses.
func (w files) allowed(req Request) error {
	for _, p := range []nodeapi.FilePath{req.Path, req.To} {
		if ReservedPath(p) && (req.Op != OpRead || p.String() != ModpackMarker) {
			return fmt.Errorf("%w: %q is cblstk's own", nodeapi.ErrInvalidFilePath, p)
		}
	}
	if !req.Running || req.Reads() {
		return nil
	}
	if slices.Contains([]Op{OpMove, OpRemove, OpApply}, req.Op) || slices.Contains(serverLists, req.Path.String()) {
		return nodeapi.ErrRunning
	}
	return w.outsideWorlds(req.Path)
}

// outsideWorlds refuses a path in a Minecraft world, unless it is in the
// world's data packs.
func (w files) outsideWorlds(p nodeapi.FilePath) error {
	if w.inWorld(p) {
		return nodeapi.ErrRunning
	}
	return nil
}

// inWorld reports whether p is in a Minecraft world, one of the folders worlds
// included, but not in its data packs.
func (w files) inWorld(p nodeapi.FilePath, worlds ...string) bool {
	dir := "."
	for name := range strings.SplitSeq(p.String(), "/") {
		if _, err := w.world.Lstat(path.Join(dir, levelFile)); err == nil || slices.Contains(worlds, dir) {
			return name != dataPacks
		}
		dir = path.Join(dir, name)
	}
	return false
}

// rootName is p as an os.Root names it.
func rootName(p nodeapi.FilePath) string { return cmp.Or(p.String(), ".") }

// stat describes p itself, once every folder on the way to it is known to be
// one, not a link.
func (w files) stat(p nodeapi.FilePath) (fs.FileInfo, error) {
	if !p.IsRoot() {
		if err := w.folder(p.Dir()); err != nil {
			return nil, err
		}
	}
	info, err := w.world.Lstat(rootName(p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", nodeapi.ErrNoFile, p)
	}
	return info, err
}

// folder makes sure p is a folder, and no link leads to it.
func (w files) folder(p nodeapi.FilePath) error {
	info, err := w.stat(p)
	if err == nil && !info.IsDir() {
		return fmt.Errorf("%w: %s", nodeapi.ErrNotFolder, p)
	}
	return err
}

// free makes sure nothing is at p, in a folder that is there.
func (w files) free(p nodeapi.FilePath) error {
	_, err := w.stat(p)
	switch {
	case err == nil:
		return fmt.Errorf("%w: %s", nodeapi.ErrFileExists, p)
	case errors.Is(err, nodeapi.ErrNoFile):
		return w.folder(p.Dir())
	}
	return err
}

// openFile opens the regular file p. The server can swap it for something
// else at any time, so it is looked at again once it is open, and opening
// never waits for the other end of a pipe.
func (w files) openFile(p nodeapi.FilePath) (*os.File, fs.FileInfo, error) {
	info, err := w.stat(p)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: %s", nodeapi.ErrNotFile, p)
	}
	f, err := w.world.OpenFile(rootName(p), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	opened, err := f.Stat()
	if err == nil && !os.SameFile(info, opened) {
		err = fmt.Errorf("%w: %s", nodeapi.ErrFileChanged, p)
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, opened, nil
}

func (w files) list(p nodeapi.FilePath) (nodeapi.FileList, error) {
	if err := w.folder(p); err != nil {
		return nodeapi.FileList{}, err
	}
	entries, err := fs.ReadDir(w.world.FS(), rootName(p))
	if err != nil {
		return nodeapi.FileList{}, err
	}
	var l nodeapi.FileList
	for _, e := range entries {
		if own(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil { // else it has just been removed
			l.Entries = append(l.Entries, entryOf(info))
		}
	}
	slices.SortFunc(l.Entries, func(a, b nodeapi.FileEntry) int {
		return cmp.Or(
			-cmp.Compare(boolInt(a.Kind == nodeapi.KindFolder), boolInt(b.Kind == nodeapi.KindFolder)),
			strings.Compare(a.Name, b.Name))
	})
	if len(l.Entries) > w.lim.entries {
		l.Entries, l.More = l.Entries[:w.lim.entries], true
	}
	return l, nil
}

// sums hashes the regular files a list of the folder p shows. One that goes
// meanwhile is left out.
func (w files) sums(p nodeapi.FilePath) ([]nodeapi.FileSum, error) {
	l, err := w.list(p)
	if err != nil {
		return nil, err
	}
	sums := []nodeapi.FileSum{}
	for _, e := range l.Entries {
		if e.Kind != nodeapi.KindFile {
			continue
		}
		file, err := p.Join(e.Name)
		if err != nil {
			return nil, err
		}
		h := sha512.New()
		size, err := w.hash(file, h)
		switch {
		case errors.Is(err, nodeapi.ErrNoFile):
			continue
		case err != nil:
			return nil, err
		}
		sums = append(sums, nodeapi.FileSum{Name: e.Name, Size: size, SHA512: hex.EncodeToString(h.Sum(nil))})
	}
	return sums, nil
}

// hash writes the file p to h, and returns its size.
func (w files) hash(p nodeapi.FilePath, h hash.Hash) (size int64, err error) {
	f, _, err := w.openFile(p)
	if err != nil {
		return size, err
	}
	defer func() { _ = f.Close() }()
	return io.Copy(h, f)
}

// sendJSON writes v where open says, unless making it failed with err.
func sendJSON(open nodeapi.FileSink, v any, err error) error {
	if err != nil {
		return err
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	out, err := open(int64(len(data)))
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// entryOf describes one entry of a folder. A name no FilePath can have is
// shown without what makes it so.
func entryOf(info fs.FileInfo) nodeapi.FileEntry {
	e := nodeapi.FileEntry{Name: info.Name(), Kind: nodeapi.KindOther, ModTime: info.ModTime()}
	if _, err := nodeapi.ParseFilePath(e.Name); err != nil {
		e.Name = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return unicode.ReplacementChar
			}
			return r
		}, e.Name)
		return e
	}
	switch {
	case info.IsDir():
		e.Kind = nodeapi.KindFolder
	case info.Mode().IsRegular():
		e.Kind, e.Size = nodeapi.KindFile, info.Size()
	}
	return e
}

func (w files) read(p nodeapi.FilePath, open nodeapi.FileSink) error {
	f, info, err := w.openFile(p)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	out, err := open(info.Size())
	if err != nil {
		return err
	}
	// Exactly the size given: a log grows while it is read.
	if _, err := io.CopyN(out, f, info.Size()); err != nil {
		return fmt.Errorf("read %s: %w", p, err)
	}
	return nil
}

func (w files) write(p nodeapi.FilePath, rule nodeapi.WriteRule, content io.Reader) error {
	perm, err := w.replaces(p, rule)
	if err != nil {
		return err
	}
	if err := w.room(); err != nil {
		return err
	}
	err = CopyFile(w.world, p.String(), perm, time.Now(), &guardedReader{r: content, files: w})
	return diskFull(err)
}

// replaces checks by rule what a write to p replaces, and returns the
// permissions of the file it writes.
func (w files) replaces(p nodeapi.FilePath, rule nodeapi.WriteRule) (fs.FileMode, error) {
	info, err := w.stat(p)
	switch {
	case errors.Is(err, nodeapi.ErrNoFile) && rule.Sum != "":
		return 0, fmt.Errorf("%w: %s is gone", nodeapi.ErrFileChanged, p)
	case errors.Is(err, nodeapi.ErrNoFile):
		return 0o644, w.folder(p.Dir())
	case err != nil:
		return 0, err
	case rule == nodeapi.WriteRule{}:
		return 0, fmt.Errorf("%w: %s", nodeapi.ErrFileExists, p)
	case !info.Mode().IsRegular():
		return 0, fmt.Errorf("%w: %s", nodeapi.ErrNotFile, p)
	case rule.Sum != "":
		return info.Mode().Perm(), w.unchanged(p, rule.Sum)
	}
	return info.Mode().Perm(), nil
}

// unchanged makes sure the file p has the SHA-256 sum.
func (w files) unchanged(p nodeapi.FilePath, sum string) error {
	h := sha256.New()
	if _, err := w.hash(p, h); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return fmt.Errorf("%w: %s", nodeapi.ErrFileChanged, p)
	}
	return nil
}

// room makes sure the world's filesystem has the space a write leaves free.
func (w files) room() error {
	free, err := w.lim.free(w.world)
	if err != nil {
		return fmt.Errorf("free space: %w", err)
	}
	if free < w.lim.minFree {
		return fmt.Errorf("%w: at least %d MB stay free", nodeapi.ErrNoSpace, w.lim.minFree>>20)
	}
	return nil
}

// guardedReader reads what a write writes, within the limits of its files.
type guardedReader struct {
	r       io.Reader
	files   files
	read    int64
	checked int64 // read at the last look at the free space
}

func (g *guardedReader) Read(b []byte) (int, error) {
	if g.read-g.checked >= g.files.lim.freeEvery {
		g.checked = g.read
		if err := g.files.room(); err != nil {
			return 0, err
		}
	}
	n, err := g.r.Read(b)
	g.read += int64(n)
	if g.read > g.files.lim.bytes {
		return 0, fmt.Errorf("%w: at most %d MB", nodeapi.ErrFileTooBig, g.files.lim.bytes>>20)
	}
	return n, err
}

// diskFull is err as ErrNoSpace, if a full disk caused it.
func diskFull(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return fmt.Errorf("%w: %w", nodeapi.ErrNoSpace, err)
	}
	return err
}

// freeSpace is the bytes an unprivileged user may still write on world's
// filesystem.
func freeSpace(world *os.Root) (uint64, error) {
	dir, err := world.Open(".")
	if err != nil {
		return 0, err
	}
	defer func() { _ = dir.Close() }()
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(int(dir.Fd()), &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

func (w files) makeDir(p nodeapi.FilePath) error {
	if err := w.free(p); err != nil {
		return err
	}
	return diskFull(Mkdir(w.world, p.String(), 0o755))
}

func (w files) move(from, to nodeapi.FilePath) error {
	if from.IsRoot() || strings.HasPrefix(to.String(), from.String()+"/") {
		return fmt.Errorf("%w: a folder can't move into itself", nodeapi.ErrInvalidFilePath)
	}
	if _, err := w.stat(from); err != nil {
		return err
	}
	if err := w.free(to); err != nil {
		return err
	}
	return w.world.Rename(from.String(), to.String())
}

func (w files) remove(p nodeapi.FilePath) error {
	if p.IsRoot() {
		return fmt.Errorf("%w: the server's own folder stays", nodeapi.ErrInvalidFilePath)
	}
	if _, err := w.stat(p); err != nil {
		return err
	}
	return w.world.RemoveAll(p.String())
}
