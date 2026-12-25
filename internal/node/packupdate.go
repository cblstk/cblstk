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
	changes := packChanges(old, to, u.Gone)
	for _, c := range changes {
		if world.TakenPath(c.Path, s.Jar) { // what the server runs until all is done
			return fmt.Errorf("%w: %q is cblstk's own", nodeapi.ErrInvalidFilePath, c.Path)
		}
	}
	staged, err := n.stageChanges(ctx, to, changes)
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
	files   map[string]packFile // by path, as if none were switched off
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
		v.files[switchedOn(path)] = packFile{path: path, sum: f.Content.SHA512(), download: f.Content}
	}
	all := n.cap(io.Discard, n.cfg.packMax, n.cfg.backups)
	for _, o := range overrides { // a later one replaces one before
		sum, err := sumOverride(ctx, o, all)
		if err != nil {
			return packVersion{}, fmt.Errorf("unpack %s: %w", o.Path, err)
		}
		v.files[switchedOn(o.Path)] = packFile{path: o.Path, sum: sum, override: &o}
	}
	return v, nil
}

// switchedOn is the path that a file at p has when it is not switched off.
func switchedOn(p nodeapi.FilePath) string {
	return path.Join(p.Dir().String(), nodeapi.SwitchName(p.Name(), false))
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
// nothing of gone: first what is put there, then what goes. The sizes of the
// new files are not known yet.
func packChanges(old, to packVersion, gone []nodeapi.PackFile) []world.Change {
	var list []world.Change
	for _, at := range slices.Sorted(maps.Keys(to.files)) {
		f := to.files[at]
		before, had := old.files[at]
		if before.sum == f.sum {
			continue
		}
		c := world.Change{Path: f.path, Sum: f.sum}
		if had { // where the server has it: on or off
			c.Path, c.Known, c.Only, c.Switched = before.path, []string{before.sum}, true, isContent(before.path)
		}
		list = append(list, c)
	}
	for _, at := range slices.Sorted(maps.Keys(old.files)) {
		if _, stays := to.files[at]; !stays {
			f := old.files[at]
			list = append(list, world.Change{Path: f.path, Known: []string{f.sum}, Switched: isContent(f.path)})
		}
	}
	for _, f := range gone {
		list = append(list, world.Change{Path: f.Path, Known: []string{f.SHA512}, Aside: f.Aside})
	}
	return list
}

// isContent reports whether the file at p is one that an owner can switch
// off: a mod, a plugin or a data pack.
func isContent(p nodeapi.FilePath) bool {
	ext := path.Ext(p.String())
	return ext == ".jar" || ext == ".zip"
}

// stageChanges puts the new files of changes, which to has, into one file
// without a name, one after the other, and sets their sizes.
func (n *Local) stageChanges(ctx context.Context, to packVersion, changes []world.Change) (file *os.File, err error) {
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
	for i := range changes {
		c := &changes[i]
		if c.Sum == "" {
			continue
		}
		if c.Size, err = n.copyFile(ctx, w, to.files[switchedOn(c.Path)]); err != nil {
			return nil, fmt.Errorf("get %s: %w", c.Path, err)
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
