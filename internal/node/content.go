package node

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
	"git.h0stb3rry.org/cblstk/cblstk/internal/world"
)

// InstallFiles starts putting files into s's folders, and returns. All of
// them are downloaded and checked first, beside the backups; only then does
// anything in s change. A file takes its place before the one it replaces
// goes. Doing the same again finishes what a crash cut short. Backups
// reports how it went.
func (n *Local) InstallFiles(_ context.Context, s nodeapi.Server, files []nodeapi.FileInstall) error {
	if err := n.startContent(s, files); err != nil {
		return fmt.Errorf("install files on server %d: %w", s.ID, err)
	}
	return nil
}

func (n *Local) startContent(s nodeapi.Server, files []nodeapi.FileInstall) error {
	r, ok := n.runner.(runner.Files)
	if !ok {
		return fmt.Errorf("this runner has no files: %w", errors.ErrUnsupported)
	}
	for _, f := range files {
		if _, err := f.Path(); err != nil {
			return err
		}
	}
	replaces := slices.ContainsFunc(files, func(f nodeapi.FileInstall) bool { return !f.Replaces.IsRoot() })
	n.mu.Lock()
	defer n.mu.Unlock()
	srv, err := n.taskServer(s.ID)
	running := err == nil && srv.state == nodeapi.StateRunning
	switch {
	case err != nil:
		return err
	case !srv.state.CanBackUp():
		return nodeapi.ErrBusy
	case running && replaces:
		return nodeapi.ErrRunning
	}
	p := placer{files: r, spec: runnerSpec(s), running: running}
	n.startTask(srv, nodeapi.TaskContent, nodeapi.BackupName{}, func() error { return n.installFiles(p, files) })
	return nil
}

func (n *Local) installFiles(p placer, files []nodeapi.FileInstall) error {
	ctx, cancel := context.WithTimeout(n.background, n.cfg.installTimeout)
	defer cancel()
	staged := make([]*os.File, 0, len(files))
	defer func() {
		for _, f := range staged {
			_ = f.Close()
		}
	}()
	for _, f := range files {
		file, err := n.stage(ctx, f.Content.URL(), f.Content.SHA512(), n.cfg.installMax)
		if err != nil {
			return fmt.Errorf("download %s: %w", f.Content.URL(), err)
		}
		staged = append(staged, file)
	}
	for i, f := range files {
		if err := p.put(n.background, f, staged[i]); err != nil {
			return fmt.Errorf("install %s: %w", f.Content.File(), err)
		}
	}
	return nil
}

// stage downloads the content at url, which hashes to sha512 and has at most
// max bytes, into a file without a name: it is gone once it is closed, also
// by a crash.
func (n *Local) stage(ctx context.Context, url, sha512 string, max int64) (*os.File, error) {
	body, err := n.fetch(ctx, url, nodeapi.ContentDownloadable)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	file, err := n.unnamed()
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(n.cap(file, max, n.cfg.backups), checked(ctx, body, "sha512:"+sha512, max)); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// unnamed is a new file beside the backups that is gone once it is closed.
func (n *Local) unnamed() (*os.File, error) {
	file, err := os.CreateTemp(n.cfg.backups, "download-*"+partSuffix)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(file.Name()); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// cap is w for at most max bytes, as long as dir's filesystem has room.
func (n *Local) cap(w io.Writer, max int64, dir string) io.Writer {
	return &capWriter{w: w, max: max, minFree: n.cfg.minFree, free: func() (uint64, error) { return n.cfg.free(dir) }}
}

// placer puts downloaded files into a server's folders.
type placer struct {
	files   runner.Files
	spec    runner.Spec
	running bool
}

func (p placer) do(ctx context.Context, req world.Request, content io.Reader) error {
	req.Running = p.running
	return p.files.File(ctx, p.spec, req, content, nil)
}

// put gives content its place as f says, then removes what it replaces.
func (p placer) put(ctx context.Context, f nodeapi.FileInstall, content io.ReadSeeker) error {
	path, err := f.Path()
	if err != nil {
		return err
	}
	rule := nodeapi.WriteRule{Replace: f.Replaces == path}
	err = p.write(ctx, path, rule, content)
	if errors.Is(err, nodeapi.ErrNoFile) { // its folder is not there
		if err = p.makeDirs(ctx, f.Dir); err == nil {
			err = p.write(ctx, path, rule, content)
		}
	}
	if errors.Is(err, nodeapi.ErrFileExists) {
		err = p.writeSame(ctx, path, content)
	}
	if err != nil || f.Replaces.IsRoot() || f.Replaces == path {
		return err
	}
	err = p.do(ctx, world.Request{Op: world.OpRemove, Path: f.Replaces}, nil)
	if errors.Is(err, nodeapi.ErrNoFile) {
		return nil
	}
	return err
}

func (p placer) write(ctx context.Context, path nodeapi.FilePath, rule nodeapi.WriteRule, content io.ReadSeeker) error {
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return p.do(ctx, world.Request{Op: world.OpWrite, Path: path, Rule: rule}, content)
}

// writeSame writes content over the file at path if that is the same
// already, as after an install that a crash cut short. Any other is
// somebody's own, and stays.
func (p placer) writeSame(ctx context.Context, path nodeapi.FilePath, content io.ReadSeeker) error {
	sum := sha256.New()
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := io.Copy(sum, content); err != nil {
		return err
	}
	err := p.write(ctx, path, nodeapi.WriteRule{Sum: fmt.Sprintf("%x", sum.Sum(nil))}, content)
	if errors.Is(err, nodeapi.ErrFileChanged) {
		return fmt.Errorf("%w: %s", nodeapi.ErrFileExists, path)
	}
	return err
}

// makeDirs makes the folder dir, and those it is in, where they are missing.
func (p placer) makeDirs(ctx context.Context, dir nodeapi.FilePath) error {
	if dir.IsRoot() {
		return nil
	}
	if err := p.makeDirs(ctx, dir.Dir()); err != nil {
		return err
	}
	err := p.do(ctx, world.Request{Op: world.OpMakeDir, Path: dir}, nil)
	if errors.Is(err, nodeapi.ErrFileExists) {
		return nil
	}
	return err
}
