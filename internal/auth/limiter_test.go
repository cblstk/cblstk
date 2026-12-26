package auth

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// attempt makes n login attempts for username from its own IP, so the
// per-IP limit stays out of the way, and reports how many were allowed.
func attempt(l *Limiter, username string, n int) int {
	allowed := 0
	for range n {
		if l.Allow(username, "ip-of-"+username) {
			allowed++
		}
	}
	return allowed
}

func TestLimiter_LocksAfterFiveAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter()
		if got := attempt(l, "alice", 5); got != 5 {
			t.Fatalf("%d of alice's first 5 attempts allowed, want all", got)
		}
		if l.Allow("alice", "ip-of-alice") {
			t.Fatal("alice's 6th attempt without a success allowed")
		}
		if l.Allow("alice", "another-ip") {
			t.Error("a lock on alice does not hold from another IP")
		}
		if !l.Allow("bob", "ip-of-bob") {
			t.Error("bob is locked by alice's attempts")
		}
		time.Sleep(time.Minute - time.Second)
		if l.Allow("alice", "ip-of-alice") {
			t.Error("alice's lock ended before a minute")
		}
		time.Sleep(time.Second)
		// Attempts refused during the lock did not count: 5 new ones go ahead.
		if got := attempt(l, "alice", 5); got != 5 {
			t.Fatalf("%d of 5 attempts after the lock allowed, want all", got)
		}
		if l.Allow("alice", "ip-of-alice") {
			t.Error("alice is not locked again after 5 more attempts")
		}
	})
}

// TestLimiter_ConcurrentAttempts checks that attempts arriving together, before
// any of them is decided, cannot get past the lock: Allow counts each one.
func TestLimiter_ConcurrentAttempts(t *testing.T) {
	l := NewLimiter()
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := range 50 {
		// One IP per attempt, so only the username lock decides.
		wg.Go(func() {
			if l.Allow("alice", string(rune('A'+i))) {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if got := allowed.Load(); got != 5 {
		t.Errorf("%d of 50 concurrent attempts allowed, want 5", got)
	}
}

func TestLimiter_LockoutDoublesUpTo15Minutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter()
		attempts := 5
		for _, want := range []time.Duration{1, 2, 4, 8, 15, 15} {
			want *= time.Minute
			attempt(l, "alice", attempts)
			time.Sleep(want - time.Second)
			if l.Allow("alice", "ip-of-alice") {
				t.Fatalf("lock ended before %v", want)
			}
			time.Sleep(time.Second)
			if !l.Allow("alice", "ip-of-alice") {
				t.Fatalf("still locked after %v", want)
			}
			attempts = 4 // the probe that just went ahead was the first of the next 5
		}
	})
}

func TestLimiter_SuccessClears(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter()
		attempt(l, "alice", 5) // first lock: 1 minute
		time.Sleep(time.Minute)
		attempt(l, "alice", 4)
		l.Succeeded("alice")
		if got := attempt(l, "alice", 5); got != 5 {
			t.Fatalf("%d of 5 attempts after a success allowed: attempts before it still count", got)
		}
		time.Sleep(time.Minute)
		if !l.Allow("alice", "ip-of-alice") {
			t.Error("the lock after a success is longer than the first one, a minute")
		}
	})
}

func TestLimiter_ForgetsAfterADay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter()
		attempt(l, "alice", 5)
		time.Sleep(time.Minute)
		attempt(l, "alice", 5) // second lock: 2 minutes
		time.Sleep(24 * time.Hour)
		if got := attempt(l, "alice", 5); got != 5 {
			t.Fatalf("%d of 5 attempts a day later allowed: old attempts still count", got)
		}
		time.Sleep(time.Minute)
		if !l.Allow("alice", "ip-of-alice") {
			t.Error("a lock a day after the last attempt is longer than the first one, a minute")
		}
		if len(l.users) != 1 || len(l.ips) != 1 {
			t.Errorf("limiter remembers %d users and %d IPs, want only alice and her IP after a day", len(l.users), len(l.ips))
		}
	})
}

func TestLimiter_LimitsAttemptsPerIP(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter()
		for i := range 20 {
			// Different usernames: the IP limit counts every attempt.
			if !l.Allow(string(rune('a'+i)), "10.0.0.1") {
				t.Fatalf("attempt %d from 10.0.0.1 refused, want 20 a minute", i+1)
			}
		}
		if l.Allow("u", "10.0.0.1") {
			t.Fatal("21st attempt in a minute from 10.0.0.1 allowed")
		}
		if !l.Allow("u", "10.0.0.2") {
			t.Error("10.0.0.2 is limited by 10.0.0.1's attempts")
		}
		time.Sleep(time.Minute)
		if !l.Allow("u", "10.0.0.1") {
			t.Error("10.0.0.1 is still limited a minute later")
		}
	})
}

// TestLimiter_PrunesEveryMinute checks that ended IP windows are dropped,
// so memory does not grow with every client ever seen, and that pruning
// runs at most once a minute, not on every attempt.
func TestLimiter_PrunesEveryMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimiter()
		l.Allow("a", "ip1") // prunes (nothing yet); ip1's window: 0s to 60s
		time.Sleep(30 * time.Second)
		l.Allow("b", "ip2") // ip2's window: 30s to 90s
		time.Sleep(30 * time.Second)
		l.Allow("c", "ip3") // a minute since the last prune: drops ip1
		if _, kept := l.ips["ip1"]; kept {
			t.Error("ip1 is kept after its window ended")
		}
		if _, kept := l.ips["ip2"]; !kept {
			t.Error("ip2 is dropped while its window is open")
		}
		time.Sleep(30 * time.Second)
		l.Allow("d", "ip4") // 30 s since the last prune: no prune
		if _, kept := l.ips["ip2"]; !kept {
			t.Error("pruned again 30 s after the last prune, want at most once a minute")
		}
	})
}

// TestLimiter_AllowIP checks that attempts without a username share the
// address's limit with the others, and leave the usernames alone.
func TestLimiter_AllowIP(t *testing.T) {
	l := NewLimiter()
	for l.Allow("alice", "10.0.0.1") {
		continue // locks alice, after five of the address's twenty
	}
	for i := range ipAttempts - maxAttempts - 1 {
		if !l.AllowIP("10.0.0.1") {
			t.Fatalf("attempt %d without a username refused", i+1)
		}
	}
	if l.AllowIP("10.0.0.1") {
		t.Error("attempts without a username are not limited")
	}
	if !l.AllowIP("10.0.0.2") {
		t.Error("another address is limited too")
	}
	if l.Allow("alice", "10.0.0.2") {
		t.Error("attempts without a username unlocked alice")
	}
}

// TestLimiter_CountsAnIPv6NetworkOnce checks that a client can't get a limit
// of its own for every address of its network, which over IPv6 are many.
func TestLimiter_CountsAnIPv6NetworkOnce(t *testing.T) {
	tests := []struct {
		name       string
		give, next string
		wantShared bool
	}{
		{name: "one /64", give: "2001:db8:1:2::1", next: "2001:db8:1:2:ffff::9", wantShared: true},
		{name: "two /64s", give: "2001:db8:1:2::1", next: "2001:db8:1:3::1"},
		{name: "two IPv4 addresses", give: "192.0.2.1", next: "192.0.2.2"},
		{name: "IPv4 written as IPv6", give: "::ffff:192.0.2.1", next: "::ffff:192.0.2.2"},
		{name: "IPv4 in both forms", give: "::ffff:192.0.2.1", next: "192.0.2.1", wantShared: true},
		{name: "keys that are no address", give: "account:alice", next: "account:bob"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := NewLimiter()
			for l.AllowIP(tt.give) {
				continue
			}
			if got := !l.AllowIP(tt.next); got != tt.wantShared {
				t.Errorf("%s shares the limit of %s: %v, want %v", tt.next, tt.give, got, tt.wantShared)
			}
		})
	}
}
