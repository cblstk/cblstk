package node

import (
	"context"
	"crypto/sha512"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// UpdatePack starts bringing s from one version of its modpack to another,
// with d as its jar, and returns. First comes the backup, if u wants one,
// then every download, beside the backups; then d, beside the old jar; and
// only then does s's world change, in one request. Backups reports how it
// went.
func (n *Local) UpdatePack(_ context.Context, s nodeapi.Server, d nodeapi.Download, u nodeapi.PackUpdate) error {
	if err := n.startUpdate(s, d, u); err != nil {
		return fmt.Errorf("update the modpack of server %d: %w", s.ID, err)
	}
	return nil
}

func (n *Local) startUpdate(s nodeapi.Server, d nodeapi.Download, u nodeapi.PackUpdate) error {
	files, ok := n.runner.(runner.Files)
	if !ok {
		return fmt.Errorf("this runner has no files: %w", errors.ErrUnsupported)
	}
	worlds, err := n.worlds()
	if err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, err := n.idleServer(s.ID)
	if err != nil {
		return err
	}
	var backup nodeapi.BackupName
	if u.Backup {
		backup = nodeapi.NewBackupName(time.Now(), nodeapi.BackupManual)
	}
	p := placer{files: files, spec: runnerSpec(s)}
	n.startTask(srv, nodeapi.TaskPack, backup, func() error {
		if u.Backup {
			if err := n.store(s.ID, backup, func(w io.Writer) error { return worlds.Pack(n.background, p.spec, w) }); err != nil {
				return fmt.Errorf("backup before the update: %w", err)
			}
		}
		return n.updatePack(p, s, d, u)
	})
	return nil
}

func (n *Local) updatePack(p placer, s nodeapi.Server, d nodeapi.Download, u nodeapi.PackUpdate) error {
	ctx, cancel := context.WithTimeout(n.background, packTimeout)
	defer cancel()
	old, err := n.openVersion(ctx, u.From, s.Jar)
	if err != nil {
		return fmt.Errorf("the old version: %w", err)
	}
	defer old.close()
	to, err := n.openVersion(ctx, u.To, d.File())
	if err != nil {
		return fmt.Errorf("the new version: %w", err)
	}
	defer to.close()
	changes, files := packChanges(old, to, u.Gone)
	for _, c := range changes {
		if world.TakenPath(c.Path, s.Jar) || world.TakenPath(c.Path, d.File()) { // what the server runs, now and afterwards
			return fmt.Errorf("%w: %q is cblstk's own", nodeapi.ErrInvalidFilePath, c.Path)
		}
	}
	staged, err := n.stageChanges(ctx, files, changes)
	if err != nil {
		return err
	}
	defer func() { _ = staged.Close() }()
	if err := n.installNew(s.Dir, d); err != nil {
		return err
	}
	content, err := world.Update{Version: u.Version, Changes: changes}.Content(staged)
	if err != nil {
		return err
	}
	return p.do(n.background, world.Request{Op: world.OpApply}, content)
}

// installNew is install, unless the jar is there.
func (n *Local) installNew(dir string, d nodeapi.Download) error {
	root, err := makeServerDir(n.cfg.servers, dir)
	if err != nil {
		return err
	}
	_, err = root.Lstat(d.File())
	_ = root.Close()
	if errors.Is(err, fs.ErrNotExist) {
		return n.install(dir, d)
	}
	return err
}

// packVersion is what one version of a modpack has for a server.
type packVersion struct {
	archive *os.File
	files   map[string]packFile // by path
}

func (v packVersion) close() { _ = v.archive.Close() }

// packFile is one file of a packVersion: a download, or an override.
type packFile struct {
	path     nodeapi.FilePath
	sum      string // SHA-512, in lower-case hex
	download nodeapi.Content
	override *world.Override // nil for a download
}

// openVersion downloads p's archive and reads what is in it, for a server
// with this jar.
func (n *Local) openVersion(ctx context.Context, p nodeapi.Modpack, jar string) (v packVersion, err error) {
	v = packVersion{files: map[string]packFile{}}
	v.archive, err = n.stage(ctx, p.URL(), p.SHA512(), nodeapi.MaxPackArchive)
	if err != nil {
		return packVersion{}, fmt.Errorf("download %s: %w", p.URL(), err)
	}
	defer func() {
		if err != nil {
			v.close()
		}
	}()
	overrides, err := openPack(v.archive, jar, p.Files())
	if err != nil {
		return packVersion{}, err
	}
	for _, f := range p.Files() {
		path, err := f.Path()
		if err != nil {
			return packVersion{}, err
		}
		v.files[path.String()] = packFile{path: path, sum: f.Content.SHA512(), download: f.Content}
	}
	all := n.cap(io.Discard, n.cfg.packMax, n.cfg.backups)
	for _, o := range overrides { // a later one replaces one before
		sum, err := sumOverride(ctx, o, all)
		if err != nil {
			return packVersion{}, fmt.Errorf("unpack %s: %w", o.Path, err)
		}
		v.files[o.Path.String()] = packFile{path: o.Path, sum: sum, override: &o}
	}
	return v, nil
}

// sumOverride returns what o hashes to. all gets what it reads too, and says
// when it is too much.
func sumOverride(ctx context.Context, o world.Override, all io.Writer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	content, err := o.Open()
	if err != nil {
		return "", err
	}
	defer func() { _ = content.Close() }()
	sum := sha512.New()
	_, err = io.Copy(io.MultiWriter(sum, all), content)
	return fmt.Sprintf("%x", sum.Sum(nil)), err
}

// packChanges is what has to change in a server that has old to have to, and
// nothing of gone: first what is put there, which files are, then what goes.
// The sizes of the new files are not known yet.
func packChanges(old, to packVersion, gone []nodeapi.PackFile) (list []world.Change, files []packFile) {
	for _, at := range slices.Sorted(maps.Keys(to.files)) {
		f := to.files[at]
		before, had := old.files[at]
		if before.sum == f.sum {
			continue
		}
		c := world.Change{Path: f.path, Sum: f.sum, Only: had}
		for _, was := range []packFile{before, old.files[otherName(at)]} { // it can have been switched
			if was.sum != "" {
				c.Known = append(c.Known, was.sum)
			}
		}
		list, files = append(list, ownersSwitch(c, old, to)), append(files, f)
	}
	for _, at := range slices.Sorted(maps.Keys(old.files)) {
		if _, stays := to.files[at]; !stays {
			f := old.files[at]
			list = append(list, ownersSwitch(world.Change{Path: f.path, Known: []string{f.sum}}, old, to))
		}
	}
	for _, f := range gone {
		list = append(list, world.Change{Path: f.Path, Known: []string{f.SHA512}, Aside: f.Aside})
	}
	return list, files
}

// ownersSwitch lets c, of a file that the pack had, find it on or off, as the
// server's owner has it. Where the pack itself has both names, or goes from
// one to the other, each is a file of its own.
func ownersSwitch(c world.Change, old, to packVersion) world.Change {
	at := c.Path.String()
	other := otherName(at)
	_, had := old.files[at]
	_, hadOther := old.files[other]
	_, hasOther := to.files[other]
	if other == "" || !had || hadOther || hasOther {
		return c
	}
	on, err := c.Path.Dir().Join(nodeapi.SwitchName(c.Path.Name(), false))
	if err != nil { // a name that can't be is not on the server
		return c
	}
	c.Path, c.Switched = on, true
	return c
}

// otherName is the path that the file at p has once its owner switches it, on
// or off. "" is for what is no mod, plugin or data pack: nobody can.
func otherName(p string) string {
	on := nodeapi.SwitchName(p, false)
	if ext := path.Ext(on); ext != ".jar" && ext != ".zip" {
		return ""
	}
	return nodeapi.SwitchName(on, on == p)
}

// stageChanges puts files, the new ones of the first of changes, into one file
// without a name, one after the other, and sets their sizes.
func (n *Local) stageChanges(ctx context.Context, files []packFile, changes []world.Change) (file *os.File, err error) {
	file, err = n.unnamed()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = file.Close()
		}
	}()
	w := n.cap(file, n.cfg.packMax, n.cfg.backups)
	for i, f := range files {
		if changes[i].Size, err = n.copyFile(ctx, w, f); err != nil {
			return nil, fmt.Errorf("get %s: %w", f.path, err)
		}
	}
	_, err = file.Seek(0, io.SeekStart)
	return file, err
}

// copyFile writes f to w.
func (n *Local) copyFile(ctx context.Context, w io.Writer, f packFile) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if f.override != nil {
		content, err := f.override.Open()
		if err != nil {
			return 0, err
		}
		defer func() { _ = content.Close() }()
		return io.Copy(w, content)
	}
	body, err := n.fetch(ctx, f.download.URL(), nodeapi.ContentDownloadable)
	if err != nil {
		return 0, err
	}
	defer func() { _ = body.Close() }()
	return io.Copy(w, checked(ctx, body, "sha512:"+f.sum, n.cfg.packMax))
}
