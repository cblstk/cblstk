package systemd

import (
	"bytes"
	"encoding/json"
	"fmt"

	"git.h0stb3rry.org/cblstk/cblstk/internal/runner"
)

// maxSpecSize bounds a spec line, its newline included. A real one is a few
// hundred bytes.
const maxSpecSize = 64 << 10

// specLine is how the node hands a server's spec to the supervisor in the
// server's unit, as one JSON line on provision.sock. The template is not in
// it: the template itself follows, and the server runs in its world.
type specLine struct {
	JavaPath   string   `json:"java_path"`
	JavaArgs   []string `json:"java_args"`
	Jar        string   `json:"jar"`
	ArgsFile   string   `json:"args_file"`
	MemLimitMB int      `json:"mem_limit_mb"`
	Port       int      `json:"port"`
}

// encodeSpec returns s as a spec line, ending in its newline. JSON escapes
// every newline inside a string, so the line has only that one.
func encodeSpec(s runner.Spec) ([]byte, error) {
	data, err := json.Marshal(specLine{JavaPath: s.JavaPath, JavaArgs: s.JavaArgs, Jar: s.Jar, ArgsFile: s.ArgsFile, MemLimitMB: s.MemLimitMB, Port: s.Port})
	if err != nil {
		return nil, fmt.Errorf("spec: %w", err)
	}
	return append(data, '\n'), nil
}

// decodeSpec reads server id's spec from a spec line. Unknown fields and
// trailing data are refused; the runner checks the values when it starts
// the server.
func decodeSpec(line string, id int64) (runner.Spec, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(line)))
	dec.DisallowUnknownFields()
	var s specLine
	if err := dec.Decode(&s); err != nil {
		return runner.Spec{}, fmt.Errorf("spec: %w", err)
	}
	if dec.More() {
		return runner.Spec{}, fmt.Errorf("spec: data after the spec")
	}
	return runner.Spec{ID: id, JavaPath: s.JavaPath, JavaArgs: s.JavaArgs, Jar: s.Jar, ArgsFile: s.ArgsFile, MemLimitMB: s.MemLimitMB, Port: s.Port}, nil
}
