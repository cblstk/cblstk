package systemd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// maxSpecSize bounds a spec file. A real one is a few hundred bytes.
const maxSpecSize = 64 << 10

// specFile is how the node hands a server's spec to the supervisor in the
// server's unit: <specs>/<id>.json, written by the node and read as the
// server's user. Template is the spec's Dir, the server's template.
type specFile struct {
	Template   string   `json:"template"`
	JavaPath   string   `json:"java_path"`
	JavaArgs   []string `json:"java_args"`
	Jar        string   `json:"jar"`
	MemLimitMB int      `json:"mem_limit_mb"`
}

// specName is the file name of server id's spec.
func specName(id int64) string { return strconv.FormatInt(id, 10) + ".json" }

// ReadSpec reads server id's spec from the specs directory. Unknown fields,
// trailing data and files over 64 KiB are refused. The runner checks the
// values when it starts the server.
func ReadSpec(specs string, id int64) (runner.Spec, error) {
	path := filepath.Join(specs, specName(id))
	data, err := readBounded(path)
	if err != nil {
		return runner.Spec{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f specFile
	if err := dec.Decode(&f); err != nil {
		return runner.Spec{}, fmt.Errorf("spec %s: %w", path, err)
	}
	if dec.More() {
		return runner.Spec{}, fmt.Errorf("spec %s: data after the spec", path)
	}
	return runner.Spec{ID: id, Dir: f.Template, JavaPath: f.JavaPath, JavaArgs: f.JavaArgs, Jar: f.Jar, MemLimitMB: f.MemLimitMB}, nil
}

// readBounded reads the file at path, refusing one larger than maxSpecSize.
func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("spec: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSpecSize+1))
	if err != nil {
		return nil, fmt.Errorf("spec %s: %w", path, err)
	}
	if len(data) > maxSpecSize {
		return nil, fmt.Errorf("spec %s: larger than %d bytes", path, maxSpecSize)
	}
	return data, nil
}
