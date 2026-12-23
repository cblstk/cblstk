package panel

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// unpacked are the folders a server's software unpacks or downloads, and
// does again when they are gone. An upgrade leaves the old version's part.
var unpacked = []string{"libraries", "versions"}

// Leftovers returns what upgrades have left in srv's folder, which holds l:
// jars of older versions, and the folders they filled. It is empty when no
// old jar is there, or if srv has a jar of its own. The jars come last:
// while one is left, so is the offer to clean up.
func Leftovers(srv Server, l nodeapi.FileList) []string {
	if srv.Software.Loader == "" {
		return nil
	}
	var folders, jars []string
	for _, e := range l.Entries {
		switch {
		case e.Kind == nodeapi.KindFolder && slices.Contains(unpacked, e.Name):
			folders = append(folders, e.Name)
		case e.Kind == nodeapi.KindFile && e.Name != srv.Jar && loaders.IsJar(e.Name):
			jars = append(jars, e.Name)
		}
	}
	if len(jars) == 0 {
		return nil
	}
	return append(folders, jars...)
}

// CleanUp removes server id's Leftovers. The node refuses while the server
// runs. by needs owner or better.
func (s *Service) CleanUp(ctx context.Context, by Actor, id int64) error {
	// Alone, so that no upgrade makes a jar the current one meanwhile.
	return s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		if srv.Software.Loader == "" {
			return nil
		}
		l, err := s.node.ListFiles(ctx, srv.spec(), nodeapi.FilePath{})
		if err != nil {
			return err
		}
		var gone []string
		defer func() { // also when only some of it went
			if len(gone) > 0 {
				s.audit(ctx, by, id, "files_cleanup", strings.Join(gone, ", "))
			}
		}()
		for _, name := range Leftovers(srv, l) {
			p, err := nodeapi.ParseFilePath(name)
			if err != nil {
				return err
			}
			if err := s.node.RemoveFile(ctx, srv.spec(), p); err != nil {
				return fmt.Errorf("clean up %s: %w", name, err)
			}
			gone = append(gone, name)
		}
		return nil
	})
}
