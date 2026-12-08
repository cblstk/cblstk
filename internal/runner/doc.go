// Package runner starts and stops server processes for a node.
//
// Implementations: a process runner (a plain child process, used in
// development and Docker) and, later, a systemd runner (systemd-run with
// MemoryMax and a dedicated user per server). Only the node package uses a
// runner.
package runner
