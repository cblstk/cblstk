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
//
// The console command "hash" prints a single "#" byte with no newline.
package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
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
	fmt.Println("[fakemc] Starting minecraft server version fake")
	if os.Getenv("FAKEMC_CHILD") == "1" {
		startChild()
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
		default:
			fmt.Printf("[fakemc] command: %s\n", line)
		}
	}
	waitForever() // stdin closed: keep running until a signal, like a real server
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
