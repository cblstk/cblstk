package panel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"maps"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// The fake node's files: f.files holds each file's content by its path, and
// a folder as a path that ends in a slash. Every call is a task.

func (f *fakeNode) ListFiles(_ context.Context, s nodeapi.Server, dir nodeapi.FilePath) (nodeapi.FileList, error) {
	if err := f.task("list %d %s", s.ID, dir); err != nil {
		return nodeapi.FileList{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var l nodeapi.FileList
	for _, name := range slices.Sorted(maps.Keys(f.files)) {
		e := nodeapi.FileEntry{Name: strings.TrimSuffix(name, "/"), Kind: nodeapi.KindFile, Size: int64(len(f.files[name]))}
		if e.Name != name {
			e.Kind = nodeapi.KindFolder
		}
		if dir.IsRoot() && !strings.Contains(e.Name, "/") {
			l.Entries = append(l.Entries, e)
		}
	}
	return l, nil
}

func (f *fakeNode) ReadFile(_ context.Context, s nodeapi.Server, p nodeapi.FilePath, open nodeapi.FileSink) error {
	if err := f.task("read %d %s", s.ID, p); err != nil {
		return err
	}
	f.mu.Lock()
	content, ok := f.files[p.String()]
	f.mu.Unlock()
	if !ok {
		return nodeapi.ErrNoFile
	}
	w, err := open(int64(len(content)))
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, content)
	return err
}

func (f *fakeNode) WriteFile(_ context.Context, s nodeapi.Server, p nodeapi.FilePath, rule nodeapi.WriteRule, content io.Reader) error {
	if err := f.task("write %d %s", s.ID, p); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	have, ok := f.files[p.String()]
	switch {
	case ok && rule == nodeapi.WriteRule{}:
		return nodeapi.ErrFileExists
	case rule.Sum != "" && (!ok || rule.Sum != sumOf(have)):
		return nodeapi.ErrFileChanged
	}
	data, err := io.ReadAll(content)
	if err != nil {
		return err
	}
	if f.files == nil {
		f.files = map[string]string{}
	}
	f.files[p.String()] = string(data)
	return nil
}

func (f *fakeNode) MakeDir(_ context.Context, s nodeapi.Server, p nodeapi.FilePath) error {
	return f.task("mkdir %d %s", s.ID, p)
}

func (f *fakeNode) MoveFile(_ context.Context, s nodeapi.Server, from, to nodeapi.FilePath) error {
	return f.task("move %d %s %s", s.ID, from, to)
}

func (f *fakeNode) RemoveFile(_ context.Context, s nodeapi.Server, p nodeapi.FilePath) error {
	return f.task("remove %d %s", s.ID, p)
}

func sumOf(content string) string {
	s := sha256.Sum256([]byte(content))
	return hex.EncodeToString(s[:])
}
