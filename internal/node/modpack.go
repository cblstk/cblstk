package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// packTimeout bounds the install of a modpack, whose files come one after
// the other: 4 GiB take an hour at 10 Mbit/s.
const packTimeout = 2 * time.Hour

// InstallPack is InstallServer for a new server that is made from the
// modpack p: its files come first and d, the jar, last. So a server with the
// jar has all of the pack, and gets nothing of it again; one without can't
// start. Backups reports how it went.
func (n *Local) InstallPack(_ context.Context, s nodeapi.Server, d nodeapi.Download, p nodeapi.Modpack) error {
	return n.startInstall(s, func() error {
		if err := n.placePack(s.Dir, d.File(), p); err != nil {
			return fmt.Errorf("modpack %s: %w", p.URL(), err)
		}
		return n.install(s.Dir, d)
	})
}

// placePack puts p's files into dir, unless jar is there.
func (n *Local) placePack(dir, jar string, p nodeapi.Modpack) (err error) {
	root, err := makeServerDir(n.cfg.servers, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if _, err := root.Lstat(jar); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	ctx, cancel := context.WithTimeout(n.background, packTimeout)
	defer cancel()
	archive, err := n.stage(ctx, p.URL(), p.SHA512(), nodeapi.MaxPackArchive)
	if err != nil {
		return err
	}
	defer func() { _ = archive.Close() }()
	overrides, err := openPack(archive, jar, p.Files())
	if err != nil {
		return err
	}
	return n.placeAll(packPlacer{ctx: ctx, root: root, disk: n.cap(io.Discard, n.cfg.packMax, n.cfg.servers)}, p.Files(), overrides)
}

// openPack returns the overrides in archive, once they and downloads are
// known to be files that a server with this jar can have.
func openPack(archive *os.File, jar string, downloads []nodeapi.FileInstall) ([]world.Override, error) {
	info, err := archive.Stat()
	if err != nil {
		return nil, err
	}
	overrides, err := world.Overrides(archive, info.Size(), jar, nodeapi.MaxPackFiles-len(downloads))
	if err != nil {
		return nil, err
	}
	return overrides, checkPlaces(downloads, overrides, jar)
}

// placeAll places downloads, then overrides, which can replace them.
func (n *Local) placeAll(place packPlacer, downloads []nodeapi.FileInstall, overrides []world.Override) error {
	for _, f := range downloads {
		if err := n.placeDownload(place, f); err != nil {
			return fmt.Errorf("download %s: %w", f.Content.URL(), err)
		}
	}
	for _, o := range overrides {
		if err := place.override(o); err != nil {
			return fmt.Errorf("unpack %s: %w", o.Path, err)
		}
	}
	return nil
}

// checkPlaces refuses downloads that a server with this jar can't have, which
// world.Overrides does for the rest, and more folders than there can be
// files: each takes a block of the disk, which nothing else counts.
func checkPlaces(downloads []nodeapi.FileInstall, overrides []world.Override, jar string) error {
	folders := map[string]bool{}
	for _, f := range downloads {
		path, err := f.Path()
		if err != nil {
			return err
		}
		if world.TakenPath(path, jar) {
			return fmt.Errorf("%w: %q is cblstk's own", nodeapi.ErrInvalidFilePath, path)
		}
		if err := addFolders(folders, path); err != nil {
			return err
		}
	}
	for _, o := range overrides {
		if err := addFolders(folders, o.Path); err != nil {
			return err
		}
	}
	return nil
}

// addFolders adds the folders that path is in to folders.
func addFolders(folders map[string]bool, path nodeapi.FilePath) error {
	for dir := path.Dir(); !dir.IsRoot() && !folders[dir.String()]; dir = dir.Dir() {
		if len(folders) == nodeapi.MaxPackFiles {
			return fmt.Errorf("the modpack has more than %d folders", nodeapi.MaxPackFiles)
		}
		folders[dir.String()] = true
	}
	return nil
}

func (n *Local) placeDownload(place packPlacer, f nodeapi.FileInstall) error {
	path, err := f.Path()
	if err != nil {
		return err
	}
	body, err := n.fetch(place.ctx, f.Content.URL(), nodeapi.ContentDownloadable)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	return place.file(path, checked(place.ctx, body, "sha512:"+f.Content.SHA512(), n.cfg.packMax))
}

// packPlacer writes a modpack's files into a new server's directory until
// ctx ends.
type packPlacer struct {
	ctx  context.Context
	root *os.Root
	disk io.Writer // gets all that is written too, and says when it is too much
}

func (p packPlacer) override(o world.Override) error {
	content, err := o.Open()
	if err != nil {
		return err
	}
	defer func() { _ = content.Close() }()
	return p.file(o.Path, content)
}

// file writes content to path, in folders that are made if missing. It
// replaces the file there.
func (p packPlacer) file(path nodeapi.FilePath, content io.Reader) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if dir := path.Dir(); !dir.IsRoot() {
		if err := p.root.MkdirAll(dir.String(), 0o700); err != nil {
			return err
		}
	}
	return world.CopyFile(p.root, path.String(), 0o600, time.Now(), io.TeeReader(content, p.disk))
}
