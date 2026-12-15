package requestproxy

import (
	"net/url"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

type Strategy int

const (
	StrategyByOrder Strategy = iota
	StrategyRandom
	StrategyIpHash
)

type ServerOptions struct {
	Id                   string
	Url                  *url.URL
	ProxyProtocolVersion byte // 0 means PROXY protocol is disabled
}

type BlockOptions struct {
	FailureThreshold int
	Cooldown         time.Duration
	MaxCooldown      time.Duration
}

type PoolMemberOptions struct {
	Server string
	Weight int64
}

type PoolOptions struct {
	Id             string
	Strategy       Strategy
	DirectFallback bool
	Members        []PoolMemberOptions
}

type Options struct {
	Servers        []ServerOptions
	Pools          []PoolOptions
	ConnectTimeout time.Duration
	Block          BlockOptions
}

type DialFailureKind string

const (
	DialFailureConnect   DialFailureKind = "connect"
	DialFailureHandshake DialFailureKind = "handshake"
)

// failures is only reset by a successful dial, so after a block expires,
// a single failure blocks the proxy again, with a doubled cooldown
type proxyBlockState struct {
	name string
	opts BlockOptions

	mu           sync.Mutex
	failures     int
	blockedUntil time.Time
	blockedBy    DialFailureKind
	nextCooldown time.Duration
}

func newProxyBlockState(name string, opts BlockOptions) *proxyBlockState {
	return &proxyBlockState{
		name:         name,
		opts:         opts,
		nextCooldown: opts.Cooldown,
	}
}

func (s *proxyBlockState) getBlockKind(now time.Time) DialFailureKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Before(s.blockedUntil) {
		return s.blockedBy
	}
	return ""
}

func (s *proxyBlockState) resetDialFailureState() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures >= s.opts.FailureThreshold {
		log.Infof("Request proxy %s is reachable again, unblocked", s.name)
	}
	s.failures = 0
	s.blockedUntil = time.Time{}
	s.blockedBy = ""
	s.nextCooldown = s.opts.Cooldown
}

func (s *proxyBlockState) recordDialFailure(now time.Time, err error) {
	kind := DialFailureConnect
	if dialErr, ok := err.(*proxyDialError); ok {
		kind = dialErr.kind
	}
	entry := log.WithField("Kind", kind)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures++
	entry.Debugf("Request proxy %s dial failed (consecutive failures: %d): %v", s.name, s.failures, err)
	if s.failures >= s.opts.FailureThreshold && !now.Before(s.blockedUntil) {
		cooldown := s.nextCooldown
		s.blockedUntil = now.Add(cooldown)
		s.blockedBy = kind
		s.nextCooldown = min(2*cooldown, s.opts.MaxCooldown)
		entry.Warnf("Request proxy %s blocked for %s after %d consecutive dial failures, last error: %v", s.name, cooldown, s.failures, err)
	}
}

// proxyCandidate is a choice of how requests reach the destination: via a proxy, or directly (proxyUrl == nil)
type proxyCandidate struct {
	name                 string
	id                   string
	proxyUrl             *url.URL
	proxyProtocolVersion byte
	dialTimeout          time.Duration
	blockState           *proxyBlockState // nil for the direct candidate, which is never blocked
}

func (c *proxyCandidate) isBlocked(now time.Time) bool {
	return c.blockState != nil && c.blockState.getBlockKind(now) != ""
}

// proxyDialError marks dial failures eligible for failover. A SOCKS5 rejection may be specific to the target.
// http.Transport keeps the dial error in the error chain, but this is not documented.
// If that ever changes, requests are just not resent via another candidate
type proxyDialError struct {
	kind DialFailureKind
	err  error
}

var _ error = &proxyDialError{}

func (e *proxyDialError) Error() string {
	return e.err.Error()
}

func (e *proxyDialError) Unwrap() error {
	return e.err
}
