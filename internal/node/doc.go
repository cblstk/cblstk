// Package node runs Minecraft servers on one machine and exposes them to the
// panel through the node API: list, start, stop, send a command, stream the
// console and read stats.
//
// The node owns the server processes and their files. It starts them through
// a runner.Runner and is the only package that calls one.
package node
