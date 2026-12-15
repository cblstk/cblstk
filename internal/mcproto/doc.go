// Package mcproto speaks just enough of the Minecraft Java protocol for
// cblstk: the codecs and packet framing, a Server List Ping client to count a
// server's players, and later the listener that answers for a sleeping
// server. Every read is bounded: a packet longer than its caller's limit is
// refused before its body is read.
package mcproto
