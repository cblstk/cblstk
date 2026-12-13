// Package runner starts and stops server processes for a node.
//
// Implementations: a process runner (a plain child process, used in
// development and Docker) and the systemd runner in package systemd (a unit
// per server, with a memory limit and a dedicated user). Only the node
// package starts servers through a runner.
package runner
