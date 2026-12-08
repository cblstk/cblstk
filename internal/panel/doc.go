// Package panel is the control plane: the UI's backend, users, roles, quotas
// and usage accounting.
//
// The panel never touches server processes or files directly. Every action
// on a server goes through the node API, even when the node runs in the
// same process (cblstk all).
package panel
