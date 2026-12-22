package unixsock

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestPeer(t *testing.T) {
	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client, err := net.Dial("unix", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	for name, conn := range map[string]net.Conn{"client": client, "server": server} {
		cred, err := Peer(conn.(*net.UnixConn))
		if err != nil || int(cred.Uid) != os.Getuid() || int(cred.Pid) != os.Getpid() {
			t.Errorf("the %s's peer = %+v, %v; want this process", name, cred, err)
		}
	}
	_ = client.Close()
	if cred, err := Peer(client.(*net.UnixConn)); err == nil {
		t.Errorf("the peer of a closed connection = %+v, want an error", cred)
	}
}
