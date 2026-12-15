// Package world reads and writes a server's world directory as an archive,
// always through an os.Root, so no name in an archive or a world reaches
// outside it. It holds the rules every archive of a world follows: the
// template copy's tar streams, and backups, which Pack writes and Restore
// unpacks. Only directories and regular files are ever written, links are
// never followed, and a file is written to a part file that is renamed into
// place once complete.
package world
