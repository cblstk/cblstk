// Package systemd runs each Minecraft server as its own systemd unit,
// cblstk-server@<id>.service, with a memory limit and a dedicated user. Inside
// the unit, a small supervisor (cblstk run-server) prepares the server's world
// directory from its template and runs java with the process runner.
package systemd
