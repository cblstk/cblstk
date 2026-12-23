package panel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// MaxTextBytes is the largest file that can be edited as text.
const MaxTextBytes = 1 << 20

// ErrNotText means a file that can't be edited as text.
var ErrNotText = errors.New("not a text file")

// Text is a file opened for editing. Saving it needs the Text it was opened
// as, with another Content.
type Text struct {
	Content string // its lines end in \n
	CRLF    bool   // in the file they end in \r\n
	Sum     string // the file's SHA-256: a file with another has changed since
}

// Every method here needs owner or better, reading included: a server's
// files hold its secrets, such as the RCON password. The rules about what
// can be read and changed are the node's.

// Files returns what is in the folder dir of server id.
func (s *Service) Files(ctx context.Context, by Actor, id int64, dir nodeapi.FilePath) (nodeapi.FileList, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return nodeapi.FileList{}, err
	}
	return s.node.ListFiles(ctx, srv.spec(), dir)
}

// Download gives open the size of server id's file p, then writes the file
// to what open returns.
func (s *Service) Download(ctx context.Context, by Actor, id int64, p nodeapi.FilePath, open nodeapi.FileSink) error {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return err
	}
	return s.node.ReadFile(ctx, srv.spec(), p, func(size int64) (io.Writer, error) {
		w, err := open(size)
		if err == nil {
			s.audit(ctx, by, id, "file_download", p.String())
		}
		return w, err
	})
}

// OpenText opens server id's file p for editing.
func (s *Service) OpenText(ctx context.Context, by Actor, id int64, p nodeapi.FilePath) (Text, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return Text{}, err
	}
	return s.openText(ctx, srv, p)
}

func (s *Service) openText(ctx context.Context, srv Server, p nodeapi.FilePath) (Text, error) {
	data, err := s.readSmall(ctx, srv, p)
	if err != nil {
		return Text{}, err
	}
	content := string(data)
	if !isText(content) {
		return Text{}, fmt.Errorf("%w: %s", ErrNotText, p)
	}
	sum := sha256.Sum256(data)
	ends := strings.Count(content, "\r\n")
	return Text{
		Content: unixLines(content),
		CRLF:    ends > 0 && ends == strings.Count(content, "\n"),
		Sum:     hex.EncodeToString(sum[:]),
	}, nil
}

// readSmall reads srv's file p, of at most MaxTextBytes.
func (s *Service) readSmall(ctx context.Context, srv Server, p nodeapi.FilePath) ([]byte, error) {
	var data bytes.Buffer
	err := s.node.ReadFile(ctx, srv.spec(), p, func(size int64) (io.Writer, error) {
		return &data, checkTextSize(size)
	})
	return data.Bytes(), err
}

func checkTextSize(size int64) error {
	if size > MaxTextBytes {
		return fmt.Errorf("%w to edit here: at most %d MB", nodeapi.ErrFileTooBig, MaxTextBytes>>20)
	}
	return nil
}

func isText(s string) bool { return utf8.ValidString(s) && !strings.Contains(s, "\x00") }

func unixLines(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// SaveText writes t.Content to server id's file p, with the line ends the
// file had, unless p has changed since t was opened.
func (s *Service) SaveText(ctx context.Context, by Actor, id int64, p nodeapi.FilePath, t Text) error {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return err
	}
	content := unixLines(t.Content) // a browser sends every line with \r\n
	if t.CRLF {
		content = strings.ReplaceAll(content, "\n", "\r\n")
	}
	switch {
	case t.Sum == "": // never opened, so nobody has seen what this replaces
		return fmt.Errorf("%w: %s", nodeapi.ErrFileChanged, p)
	case !isText(content):
		return fmt.Errorf("%w: %s", ErrNotText, p)
	}
	if err := checkTextSize(int64(len(content))); err != nil {
		return err
	}
	return s.writeFile(ctx, by, srv, p, nodeapi.WriteRule{Sum: t.Sum}, strings.NewReader(content))
}

// Upload writes content to server id's file p: a new one, or over any that
// is there if replace is set.
func (s *Service) Upload(ctx context.Context, by Actor, id int64, p nodeapi.FilePath, replace bool, content io.Reader) error {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return err
	}
	return s.writeFile(ctx, by, srv, p, nodeapi.WriteRule{Replace: replace}, content)
}

// writeFile writes srv's file p for by, and audits it.
func (s *Service) writeFile(ctx context.Context, by Actor, srv Server, p nodeapi.FilePath, rule nodeapi.WriteRule, content io.Reader) error {
	if err := s.node.WriteFile(ctx, srv.spec(), p, rule, content); err != nil {
		return err
	}
	s.audit(ctx, by, srv.ID, "file_write", p.String())
	return nil
}

// MakeDir makes the folder p in server id.
func (s *Service) MakeDir(ctx context.Context, by Actor, id int64, p nodeapi.FilePath) error {
	return s.changeFile(ctx, by, id, "folder_create", p.String(), func(spec nodeapi.Server) error {
		return s.node.MakeDir(ctx, spec, p)
	})
}

// MoveFile moves from in server id to to, which must be free.
func (s *Service) MoveFile(ctx context.Context, by Actor, id int64, from, to nodeapi.FilePath) error {
	return s.changeFile(ctx, by, id, "file_move", from.String()+" to "+to.String(), func(spec nodeapi.Server) error {
		return s.node.MoveFile(ctx, spec, from, to)
	})
}

// RemoveFile removes p from server id, with all a folder holds.
func (s *Service) RemoveFile(ctx context.Context, by Actor, id int64, p nodeapi.FilePath) error {
	return s.changeFile(ctx, by, id, "file_delete", p.String(), func(spec nodeapi.Server) error {
		return s.node.RemoveFile(ctx, spec, p)
	})
}

// changeFile has change do something to server id's files for by, and
// audits it as action.
func (s *Service) changeFile(ctx context.Context, by Actor, id int64, action, detail string, change func(nodeapi.Server) error) error {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return err
	}
	if err := change(srv.spec()); err != nil {
		return err
	}
	s.audit(ctx, by, id, action, detail)
	return nil
}
