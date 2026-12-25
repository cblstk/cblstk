package modrinth

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const (
	// maxPackIndex caps an index: some 7,000 files, where the longest of 50
	// popular packs lists 502 for a server.
	maxPackIndex = 4 << 20
	// packIndex is the file in a pack's archive that says what is in it.
	packIndex = "modrinth.index.json"
)

// ErrInvalidPack means a modpack is broken, or that cblstk can't make a
// server of it. The error says why, and names the file it is about.
var ErrInvalidPack = errors.New("not a modpack cblstk can install")

// Pack is what a modpack's index says a server made of it needs. The files
// that come inside its archive are not in the index.
type Pack struct {
	Loader loaders.Loader
	Game   string
	Build  string // as loaders.Client.Pin takes it
	Files  []nodeapi.FileInstall
	Size   int64           // of Files, in bytes, as the index says
	Pack   nodeapi.Modpack // what a node installs: Files, and those in the archive
}

// packLoaders are what an index calls the loaders. Modrinth has no packs for
// Paper.
var packLoaders = map[string]loaders.Loader{
	"fabric-loader": loaders.Fabric,
	"forge":         loaders.Forge,
	"neoforge":      loaders.NeoForge,
}

// Pack reads the index of v, a version of a modpack, without the rest of its
// archive. A v that is something else is ErrInvalidPack.
func (c *Client) Pack(ctx context.Context, v Version) (Pack, error) {
	rawURL, size := v.archive.url, v.archive.size
	u, err := url.Parse(rawURL)
	if err != nil || !nodeapi.ContentDownloadable(u) {
		return Pack{}, fmt.Errorf("%w: its archive, %q, is not on Modrinth", ErrInvalidPack, rawURL)
	}
	if size < 1 || size > nodeapi.MaxPackArchive {
		return Pack{}, fmt.Errorf("%w: its archive has %d bytes, not 1 to %d", ErrInvalidPack, size, nodeapi.MaxPackArchive)
	}
	index, err := readIndex(c.site.Ranged(ctx, c.Files+u.EscapedPath(), size), size)
	if errors.Is(err, metadata.ErrNotFound) {
		return Pack{}, fmt.Errorf("modpack: %w: %w", ErrNotFound, err)
	}
	if err != nil {
		return Pack{}, fmt.Errorf("modpack: %w", err)
	}
	p, err := parsePack(index)
	if err != nil {
		return Pack{}, err
	}
	if p.Pack, err = nodeapi.ParseModpack(rawURL, v.archive.sha512, p.Files); err != nil {
		return Pack{}, fmt.Errorf("%w: %w", ErrInvalidPack, err)
	}
	return p, nil
}

// readIndex returns the index in a pack's archive. An error that is not
// ErrInvalidPack is one of reading archive.
func readIndex(archive io.ReaderAt, size int64) ([]byte, error) {
	z, err := zip.NewReader(archive, size)
	if err != nil {
		return nil, unzipped(err)
	}
	i := slices.IndexFunc(z.File, func(f *zip.File) bool { return f.Name == packIndex })
	if i < 0 {
		return nil, fmt.Errorf("%w: it has no %s", ErrInvalidPack, packIndex)
	}
	f, err := z.File[i].Open()
	if err != nil {
		return nil, unzipped(err)
	}
	defer func() { _ = f.Close() }()
	index, err := io.ReadAll(io.LimitReader(f, maxPackIndex+1))
	if err != nil {
		return nil, unzipped(err)
	}
	if len(index) > maxPackIndex {
		return nil, fmt.Errorf("%w: its index is too big", ErrInvalidPack)
	}
	return index, nil
}

// unzipped is err, as ErrInvalidPack if it is about the archive and not
// about reading it.
func unzipped(err error) error {
	var corrupt flate.CorruptInputError
	if errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrAlgorithm) || errors.Is(err, zip.ErrChecksum) || errors.As(err, &corrupt) {
		return fmt.Errorf("%w: %w", ErrInvalidPack, err)
	}
	return err
}

// rawPack is a pack's index, as the .mrpack format has it.
type rawPack struct {
	Format       int               `json:"formatVersion"`
	Game         string            `json:"game"`
	Dependencies map[string]string `json:"dependencies"`
	Files        rawPackFiles      `json:"files"`
}

// rawPackFiles are the files of an index that are not idle.
type rawPackFiles []rawPackFile

// UnmarshalJSON stops at the first file too many, idle ones included: an
// index has room for far more than fit in memory.
func (l *rawPackFiles) UnmarshalJSON(data []byte) error {
	*l = nil
	d := json.NewDecoder(bytes.NewReader(data))
	switch start, err := d.Token(); {
	case err != nil:
		return err
	case start == nil: // null
		return nil
	case start != json.Delim('['):
		return errors.New("its files are no list")
	}
	for n := 0; d.More(); n++ {
		if n == nodeapi.MaxPackFiles {
			return fmt.Errorf("it lists more than %d files", nodeapi.MaxPackFiles)
		}
		var f rawPackFile
		if err := d.Decode(&f); err != nil {
			return err
		}
		if !f.idle() {
			*l = append(*l, f)
		}
	}
	return nil
}

type rawPackFile struct {
	Path   string `json:"path"`
	Hashes struct {
		SHA512 string `json:"sha512"`
	} `json:"hashes"`
	Env struct {
		Server string `json:"server"` // required, optional or unsupported
	} `json:"env"`
	Downloads []string `json:"downloads"` // the same file, from different places
	Size      int64    `json:"fileSize"`
}

// parsePack reads a pack's index. What is idle is left out, and what a
// server doesn't need but can have is not.
func parsePack(index []byte) (Pack, error) {
	var raw rawPack
	if err := json.Unmarshal(index, &raw); err != nil {
		return Pack{}, fmt.Errorf("%w: its index: %w", ErrInvalidPack, err)
	}
	if raw.Format != 1 || raw.Game != "minecraft" {
		return Pack{}, fmt.Errorf("%w: it is for %q, in format %d", ErrInvalidPack, raw.Game, raw.Format)
	}
	p, err := runsOn(raw.Dependencies)
	if err != nil {
		return Pack{}, fmt.Errorf("%w: %w", ErrInvalidPack, err)
	}
	if err := p.addAll(raw.Files); err != nil {
		return Pack{}, err
	}
	return p, nil
}

// addAll adds files to p's. The same file listed twice counts once.
func (p *Pack) addAll(files rawPackFiles) error {
	hashes := map[string]string{} // by path
	for _, f := range files {
		if hash, twice := hashes[f.Path]; twice && hash == f.Hashes.SHA512 {
			continue
		} else if twice {
			return fmt.Errorf("%w: file %q: there are two", ErrInvalidPack, f.Path)
		}
		hashes[f.Path] = f.Hashes.SHA512
		if err := p.add(f); err != nil {
			return err
		}
	}
	return nil
}

// add adds f to p's files.
func (p *Pack) add(f rawPackFile) error {
	install, err := f.install()
	if err != nil {
		return fmt.Errorf("%w: file %q: %w", ErrInvalidPack, f.Path, err)
	}
	if f.Size > nodeapi.MaxPackSize-p.Size {
		return fmt.Errorf("%w: its files have more than %d GiB", ErrInvalidPack, nodeapi.MaxPackSize>>30)
	}
	p.Files, p.Size = append(p.Files, install), p.Size+f.Size
	return nil
}

// runsOn is a pack without its files: what a server needs to run it.
func runsOn(dependencies map[string]string) (Pack, error) {
	p := Pack{Loader: loaders.Vanilla, Game: dependencies["minecraft"]}
	if p.Game == "" {
		return Pack{}, errors.New("it names no Minecraft version")
	}
	for _, name := range slices.Sorted(maps.Keys(dependencies)) {
		if name == "minecraft" {
			continue
		}
		l, ok := packLoaders[name]
		switch {
		case !ok:
			return Pack{}, fmt.Errorf("it needs %s, which cblstk can't install", name)
		case dependencies[name] == "":
			return Pack{}, fmt.Errorf("it names no build of %s", name)
		case p.Loader != loaders.Vanilla:
			return Pack{}, errors.New("it needs more than one loader")
		}
		p.Loader, p.Build = l, dependencies[name]
	}
	return p, nil
}

// idle reports whether f does nothing on a server: only players need it, or
// the pack's author switched it off, as launchers do by its name.
func (f rawPackFile) idle() bool {
	return f.Env.Server == "unsupported" || strings.HasSuffix(f.Path, ".disabled")
}

// install is f as a node installs it, from Modrinth's own host only.
func (f rawPackFile) install() (nodeapi.FileInstall, error) {
	if f.Size < 0 {
		return nodeapi.FileInstall{}, fmt.Errorf("a size of %d bytes", f.Size)
	}
	i := slices.IndexFunc(f.Downloads, func(raw string) bool {
		u, err := url.Parse(raw)
		return err == nil && nodeapi.ContentDownloadable(u)
	})
	if i < 0 {
		return nodeapi.FileInstall{}, errors.New("it is not on Modrinth")
	}
	at, err := nodeapi.ParseFilePath(f.Path)
	if err != nil {
		return nodeapi.FileInstall{}, err
	}
	folder, name := path.Split(at.String())
	dir, err := nodeapi.ParseFilePath(strings.TrimSuffix(folder, "/"))
	if err != nil {
		return nodeapi.FileInstall{}, err
	}
	content, err := nodeapi.ParseContent(f.Downloads[i], name, f.Hashes.SHA512)
	return nodeapi.FileInstall{Content: content, Dir: dir}, err
}
