// Command fakemc stands in for a Minecraft server in tests and development,
// so neither needs Java. It accepts and ignores the java command line, prints
// what a server prints at start-up, echoes console commands and exits 0 on
// "stop".
//
// Behaviour is set with environment variables, because the java-style
// arguments it receives (-Xmx512M -jar server.jar nogui) are not Go flags:
//
//	FAKEMC_READY_AFTER  delay before the "Done" line (default 50ms)
//	FAKEMC_CRASH_AFTER  exit with code 3 after this delay
//	FAKEMC_IGNORE_STOP  "1": ignore the stop command
//	FAKEMC_IGNORE_TERM  "1": ignore SIGTERM (otherwise it exits 143 on SIGTERM)
//	FAKEMC_CHILD        "1": start a child process that shares the output and
//	                    only dies with the whole process group
//	FAKEMC_PLAYERS      answer status pings on 127.0.0.1 at the --port
//	                    argument, with this many players online of 20
//
// With --installServer among its arguments it stands in for Forge's and
// NeoForge's installer instead, and exits:
//
//	FAKEMC_INSTALLS     the args file it leaves, under the working directory;
//	                    none if empty
//	FAKEMC_INSTALL_FOR  how long that takes (default none)
//	FAKEMC_INSTALL_CODE what it exits with (default 0)
//
// Like java, it refuses to start from an @argument file that is not there.
//
// The console command "hash" prints a single "#" byte with no newline,
// "save-off" prints a server's answer to it, and "save-all flush" prints the
// line a server prints once it saved its world.
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/mcproto"
)

func main() {
	if os.Getenv("FAKEMC_IGNORE_TERM") == "1" {
		signal.Ignore(syscall.SIGTERM) // Go does not keep an inherited SIG_IGN across exec
	}
	if os.Getenv("FAKEMC_ROLE") == "child" {
		fmt.Println("[fakemc] child running")
		waitForever()
	}
	if os.Getenv("FAKEMC_IGNORE_TERM") == "1" {
		signal.Ignore(syscall.SIGTERM)
	} else {
		// Exit 143 like a JVM does on SIGTERM, so tests can tell it from SIGKILL.
		term := make(chan os.Signal, 1)
		signal.Notify(term, syscall.SIGTERM)
		go func() {
			<-term
			fmt.Println("[fakemc] got SIGTERM")
			os.Exit(143)
		}()
	}
	fmt.Printf("[fakemc] args: %s\n", strings.Join(os.Args[1:], " "))
	fmt.Fprintln(os.Stderr, "[fakemc] stderr is captured")
	if slices.Contains(os.Args, "--installServer") {
		install()
	}
	checkArgsFiles()
	fmt.Println("[fakemc] Starting minecraft server version fake")
	if os.Getenv("FAKEMC_CHILD") == "1" {
		startChild()
	}

	if players := os.Getenv("FAKEMC_PLAYERS"); players != "" {
		serveStatus(players)
	}
	if d := envDuration("FAKEMC_CRASH_AFTER", 0); d > 0 {
		time.AfterFunc(d, func() {
			fmt.Println("[fakemc] crashing")
			os.Exit(3)
		})
	}
	time.Sleep(envDuration("FAKEMC_READY_AFTER", 50*time.Millisecond))
	fmt.Println(`[fakemc] [Server thread/INFO]: Done (0.050s)! For help, type "help"`)

	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		line := in.Text()
		switch {
		case line == "stop" && os.Getenv("FAKEMC_IGNORE_STOP") != "1":
			fmt.Println("[fakemc] Stopping the server")
			os.Exit(0)
		case line == "hash":
			fmt.Print("#")
		case line == "save-off":
			fmt.Println("[fakemc] [Server thread/INFO]: Automatic saving is now disabled")
		case line == "save-all flush":
			fmt.Println("[fakemc] [Server thread/INFO]: Saving the game (this may take a moment!)")
			fmt.Println("[fakemc] [Server thread/INFO]: Saved the game")
		default:
			fmt.Printf("[fakemc] command: %s\n", line)
		}
	}
	waitForever() // stdin closed: keep running until a signal, like a real server
}

// install is an installer's run.
func install() {
	fmt.Println("[fakemc] installing")
	time.Sleep(envDuration("FAKEMC_INSTALL_FOR", 0))
	if file := os.Getenv("FAKEMC_INSTALLS"); file != "" {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			fmt.Println("[fakemc] install:", err)
			os.Exit(2)
		}
		if err := os.WriteFile(file, []byte("-Dfake=1\n"), 0o644); err != nil {
			fmt.Println("[fakemc] install:", err)
			os.Exit(2)
		}
	}
	code, _ := strconv.Atoi(os.Getenv("FAKEMC_INSTALL_CODE")) // 0 unless it is a number
	fmt.Println("[fakemc] installer exits with", code)
	os.Exit(code)
}

// checkArgsFiles exits 1, as java does, when an @argument file is missing.
func checkArgsFiles() {
	for _, arg := range os.Args[1:] {
		if file, ok := strings.CutPrefix(arg, "@"); ok {
			if _, err := os.Stat(file); err != nil {
				fmt.Println("[fakemc] could not open", arg)
				os.Exit(1)
			}
		}
	}
}

// startChild starts a copy of fakemc as a child that writes to the same
// output and only dies when its process group is signalled.
func startChild() {
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), "FAKEMC_ROLE=child")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		fmt.Println("[fakemc] child failed:", err)
		os.Exit(4)
	}
}

// waitForever blocks until SIGINT. A signal channel, unlike select {}, keeps
// the runtime's deadlock detector quiet.
func waitForever() {
	wait := make(chan os.Signal, 1)
	signal.Notify(wait, syscall.SIGINT)
	<-wait
	os.Exit(130)
}

func envDuration(name string, def time.Duration) time.Duration {
	d, err := time.ParseDuration(os.Getenv(name))
	if err != nil {
		return def
	}
	return d
}

// serveStatus answers status pings on the --port argument, as a server
// does once it is up, with players online of 20.
func serveStatus(players string) {
	online, err := strconv.Atoi(players)
	i := slices.Index(os.Args, "--port")
	if err != nil || i < 0 || i+1 >= len(os.Args) {
		fmt.Println("[fakemc] FAKEMC_PLAYERS needs a number and --port")
		os.Exit(2)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", os.Args[i+1]))
	if err != nil {
		fmt.Println("[fakemc] listen:", err)
		os.Exit(2)
	}
	status := fmt.Sprintf(`{"version":{"name":"fake","protocol":769},"players":{"max":20,"online":%d},"description":"fakemc"}`, online)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go answerStatus(conn, status)
		}
	}()
}

// answerStatus reads a handshake and a status request on conn, and answers
// with status, then a ping with its pong.
func answerStatus(conn net.Conn, status string) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	for range 2 {
		if _, err := mcproto.ReadPacket(conn, 512); err != nil {
			return
		}
	}
	var out bytes.Buffer
	out.Write(mcproto.AppendPacket(nil, mcproto.Packet{ID: 0, Data: mcproto.AppendString(nil, status)}))
	if _, err := conn.Write(out.Bytes()); err != nil {
		return
	}
	if p, err := mcproto.ReadPacket(conn, 512); err == nil && p.ID == 1 {
		_, _ = conn.Write(mcproto.AppendPacket(nil, p))
	}
}
