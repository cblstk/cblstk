package auth

import (
	"maps"
	"net/netip"
	"sync"
	"time"
)

// Login limits. A username is locked after maxAttempts attempts without a
// successful login; each further lock lasts twice as long, up to
// maxLockout. A successful login, or a day without attempts, starts the
// username afresh.
// Each client IP, or IPv6 /64 network, gets ipAttempts attempts per ipWindow,
// whatever the usernames.
const (
	maxAttempts  = 5
	firstLockout = time.Minute
	maxLockout   = 15 * time.Minute
	forgetAfter  = 24 * time.Hour
	ipAttempts   = 20
	ipWindow     = time.Minute
	pruneEvery   = time.Minute
)

// Limiter limits login attempts per username and per client IP. It keeps
// its counts in memory, so a restart clears them. It is safe for
// concurrent use. The caller passes usernames in one canonical form, or
// each spelling of a name gets its own count.
type Limiter struct {
	mu        sync.Mutex
	users     map[string]*userState
	ips       map[string]*ipState
	lastPrune time.Time
}

type userState struct {
	attempts    int // since the last lock
	lockouts    int // since the last success
	lockedUntil time.Time
	lastAttempt time.Time
}

type ipState struct {
	attempts    int
	windowStart time.Time
}

// NewLimiter returns a Limiter with no attempts recorded.
func NewLimiter() *Limiter {
	return &Limiter{users: make(map[string]*userState), ips: make(map[string]*ipState)}
}

// Allow counts a login attempt for username from ip and reports whether it
// may go ahead: ip is under its limit and username is not locked. Every
// allowed attempt counts as a failure until Succeeded says otherwise, so
// attempts that arrive together cannot get past the lock while their
// passwords are still being checked. The maxAttempts-th attempt locks the
// username for the attempts after it.
func (l *Limiter) Allow(username, ip string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(now)
	if !l.countAttempt(ip, now) {
		return false
	}
	u, known := l.users[username]
	if !known {
		u = &userState{}
		l.users[username] = u
	}
	if now.Before(u.lockedUntil) {
		return false
	}
	u.attempts++
	u.lastAttempt = now
	if u.attempts == maxAttempts {
		u.attempts = 0
		u.lockouts++
		u.lockedUntil = now.Add(lockout(u.lockouts))
	}
	return true
}

// AllowIP counts an attempt from ip that names no user, such as a passkey's,
// and reports whether it may go ahead. It locks and unlocks no username.
func (l *Limiter) AllowIP(ip string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(now)
	return l.countAttempt(ip, now)
}

// Succeeded records a successful login for username, clearing its attempts
// and locks. The caller calls it only once every factor has passed.
func (l *Limiter) Succeeded(username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.users, username)
}

// countAttempt counts an attempt from ip in its current window and reports
// whether the window still has room.
func (l *Limiter) countAttempt(ip string, now time.Time) bool {
	ip = client(ip)
	s, known := l.ips[ip]
	if !known || !now.Before(s.windowStart.Add(ipWindow)) {
		s = &ipState{windowStart: now}
		l.ips[ip] = s
	}
	s.attempts++
	return s.attempts <= ipAttempts
}

// client is what an attempt from ip counts against: ip itself, or its /64 for
// IPv6, where one client has the whole network's addresses to choose from.
func client(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip // a key that is no address, such as an account's
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	network, _ := addr.Prefix(64) // can't fail: an IPv6 address has 128 bits
	return network.String()
}

// prune forgets, at most once per pruneEvery, usernames that are not locked
// and have had no attempt for forgetAfter, and IPs whose window has ended.
func (l *Limiter) prune(now time.Time) {
	if now.Sub(l.lastPrune) < pruneEvery {
		return
	}
	l.lastPrune = now
	maps.DeleteFunc(l.users, func(_ string, u *userState) bool {
		return now.Sub(u.lastAttempt) >= forgetAfter && !now.Before(u.lockedUntil)
	})
	maps.DeleteFunc(l.ips, func(_ string, s *ipState) bool {
		return !now.Before(s.windowStart.Add(ipWindow))
	})
}

// lockout is how long the n-th lock in a row lasts: firstLockout, doubling
// each time, at most maxLockout. Capping at each step keeps d from
// overflowing however many locks there were.
func lockout(n int) time.Duration {
	d := firstLockout
	for range n - 1 {
		d = min(2*d, maxLockout)
	}
	return d
}
