package requestproxy

import (
	"context"
	"errors"
	"fmt"
	"github.com/Fallen-Breath/pavonis/internal/utils"
	proxyproto "github.com/pires/go-proxyproto"
	log "github.com/sirupsen/logrus"
	"golang.org/x/net/proxy"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

type HttpTransportCache struct {
	maxSize int
	idleTTL time.Duration

	cache        *sync.Map
	mu           sync.Mutex
	shutdown     bool
	houseKeeping *time.Ticker
}

type transportKey struct {
	isolationKey             string
	proxyId                  string // empty for direct connections
	localAddress             string
	proxyProtocolSource      string
	proxyProtocolDestination string
}

type transportEntry struct {
	localAddress net.IP
	transport    *http.Transport
	lastUsed     time.Time
	inUseCount   int
}

func NewHttpTransportCache(maxSize int, idleTTL time.Duration) *HttpTransportCache {
	cache := &HttpTransportCache{
		maxSize:      maxSize,
		idleTTL:      idleTTL,
		cache:        &sync.Map{},
		houseKeeping: time.NewTicker(1 * time.Second),
	}
	go cache.runTransportCleanupLoop()
	return cache
}

type ProxyProtocolAddrs struct {
	Source      netip.AddrPort
	Destination netip.AddrPort
}

type TransportReleaser func()

type proxyAttemptHookKey struct{}

// WithAttemptHook reports each exit attempted under ctx to hook. An empty id indicates a direct attempt
func WithAttemptHook(ctx context.Context, hook func(id string)) context.Context {
	if outer, ok := ctx.Value(proxyAttemptHookKey{}).(func(string)); ok {
		inner := hook
		hook = func(id string) {
			inner(id)
			outer(id)
		}
	}
	return context.WithValue(ctx, proxyAttemptHookKey{}, hook)
}

type TransportOptions struct {
	IsolationKey       string // connections are never shared between different isolation keys
	ProxySelectionKey  string // with the ip_hash request proxy strategy, requests with the same key prefer the same proxy
	LocalAddress       net.IP
	ProxyProtocolAddrs *ProxyProtocolAddrs // must not be nil if pool.NeedsProxyProtocolAddrs() returns true

	// CheckDirectDialAddr vetoes direct connections by the resolved address. It must not vary within an IsolationKey
	CheckDirectDialAddr func(addr netip.AddrPort) error
}

func (c *HttpTransportCache) GetTransport(pool *Pool, opts TransportOptions) (http.RoundTripper, TransportReleaser) {
	transport := &proxyFailoverTransport{
		cache: c,
		pool:  pool,
		opts:  opts,
	}
	return transport, transport.release
}

// Only requests without a body are resent via the next candidate,
// since http.Transport closes the request body when RoundTrip fails
type proxyFailoverTransport struct {
	cache *HttpTransportCache
	pool  *Pool
	opts  TransportOptions

	mu        sync.Mutex
	released  bool
	releasers []TransportReleaser
}

var _ http.RoundTripper = &proxyFailoverTransport{}

func (t *proxyFailoverTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	selection := t.pool.begin(t.opts.ProxySelectionKey)
	candidate := selection.next(time.Now())
	for {
		transport, err := t.acquireTransport(candidate)
		if err != nil {
			if req.Body != nil {
				_ = req.Body.Close()
			}
			return nil, err
		}

		if hook, ok := req.Context().Value(proxyAttemptHookKey{}).(func(string)); ok {
			hook(candidate.id)
		}
		resp, err := transport.RoundTrip(req)
		if err == nil {
			return resp, nil
		}

		var dialErr *proxyDialError
		if !errors.As(err, &dialErr) || (req.Body != nil && req.Body != http.NoBody) || req.Context().Err() != nil {
			return nil, err
		}
		next := selection.next(time.Now())
		if next == nil {
			return nil, err
		}
		log.WithField("Kind", dialErr.kind).Infof("Request proxy %s dial failed, sending the request via %s instead: %v", candidate.name, next.name, err)
		candidate = next
	}
}

func (t *proxyFailoverTransport) acquireTransport(candidate *proxyCandidate) (*http.Transport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.released {
		return nil, fmt.Errorf("transport has been released")
	}
	transport, releaser, err := t.cache.acquireTransport(candidate, t.opts)
	if err != nil {
		return nil, err
	}
	t.releasers = append(t.releasers, releaser)
	return transport, nil
}

func (t *proxyFailoverTransport) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.released = true
	for _, releaser := range t.releasers {
		releaser()
	}
	t.releasers = nil
}

func (c *HttpTransportCache) acquireTransport(candidate *proxyCandidate, opts TransportOptions) (*http.Transport, TransportReleaser, error) {
	localAddress, proxyProtocolAddrs := opts.LocalAddress, opts.ProxyProtocolAddrs
	var proxyProtocolHeader *proxyproto.Header
	if candidate.proxyProtocolVersion != 0 {
		if proxyProtocolAddrs == nil {
			return nil, nil, fmt.Errorf("PROXY protocol addresses are required for proxy %s", candidate.name)
		}
		proxyProtocolHeader = utils.NewProxyProtocolHeader(candidate.proxyProtocolVersion, proxyProtocolAddrs.Source, proxyProtocolAddrs.Destination)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.shutdown {
		return nil, nil, fmt.Errorf("HttpTransportCache has been shutdown")
	}

	key := transportKey{
		isolationKey: opts.IsolationKey,
		proxyId:      candidate.id,
		localAddress: localAddress.String(),
	}
	if proxyProtocolHeader != nil {
		key.proxyProtocolSource = proxyProtocolHeader.SourceAddr.String()
		key.proxyProtocolDestination = proxyProtocolHeader.DestinationAddr.String()
	}
	entry, ok := c.cache.Load(key)
	if !ok {
		transport, err := newProxyCandidateTransport(candidate, localAddress, proxyProtocolHeader, opts.CheckDirectDialAddr)
		if err != nil {
			return nil, nil, err
		}
		entry = &transportEntry{
			localAddress: localAddress,
			transport:    transport,
			lastUsed:     time.Now(),
			inUseCount:   0,
		}
		c.cache.Store(key, entry)
		log.Debugf("Created new transport for proxy %s, local address %q", candidate.name, localAddress)
	}

	entry.(*transportEntry).inUseCount++
	entry.(*transportEntry).lastUsed = time.Now()

	releaseFunc := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		entry.(*transportEntry).inUseCount--
		entry.(*transportEntry).lastUsed = time.Now()
	}

	return entry.(*transportEntry).transport, releaseFunc, nil
}

type dialContextFunc func(context.Context, string, string) (net.Conn, error)

func (f dialContextFunc) Dial(network, addr string) (net.Conn, error) {
	return f(context.Background(), network, addr)
}

func (f dialContextFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

func newProxyCandidateTransport(candidate *proxyCandidate, localAddress net.IP, proxyProtocolHeader *proxyproto.Header, checkDirectDialAddr func(netip.AddrPort) error) (*http.Transport, error) {
	var localAddr net.Addr
	if localAddress != nil {
		localAddr = &net.TCPAddr{IP: localAddress}
	}
	dialer := &net.Dialer{
		Timeout:   candidate.dialTimeout,
		KeepAlive: 30 * time.Second,
		LocalAddr: localAddr,
	}
	if candidate.proxyUrl == nil && checkDirectDialAddr != nil {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			addr, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			return checkDirectDialAddr(addr)
		}
	}

	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, &proxyDialError{kind: DialFailureConnect, err: err}
		}
		if proxyProtocolHeader != nil {
			deadline, ok := ctx.Deadline()
			if !ok {
				deadline = time.Now().Add(dialer.Timeout)
			}
			_ = conn.SetWriteDeadline(deadline)
			_, err = proxyProtocolHeader.WriteTo(conn)
			_ = conn.SetWriteDeadline(time.Time{})
			if err != nil {
				_ = conn.Close()
				return nil, &proxyDialError{kind: DialFailureConnect, err: fmt.Errorf("failed to write PROXY protocol header to proxy: %w", err)}
			}
		}
		return conn, nil
	}

	// net/http negotiates SOCKS5 after DialContext returns, outside our dial timeout.
	proxyUrl := candidate.proxyUrl
	if proxyUrl != nil && (proxyUrl.Scheme == "socks5" || proxyUrl.Scheme == "socks5h") {
		socks, err := proxy.FromURL(proxyUrl, dialContextFunc(dial))
		if err != nil {
			return nil, err
		}
		socksDialer := socks.(proxy.ContextDialer)
		proxyUrl = nil
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, candidate.dialTimeout)
			defer cancel()
			conn, err := socksDialer.DialContext(ctx, network, addr)
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				return nil, &proxyDialError{kind: DialFailureHandshake, err: err}
			}
			return conn, err
		}
	}

	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if candidate.blockState != nil && ctx.Err() == nil {
				var dialErr *proxyDialError
				if errors.As(err, &dialErr) {
					candidate.blockState.recordDialFailure(time.Now(), dialErr)
				} else {
					candidate.blockState.resetDialFailureState()
				}
			}
			return conn, err
		},
		Proxy:                 http.ProxyURL(proxyUrl),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   32,
		MaxConnsPerHost:       4,
	}, nil
}

func (c *HttpTransportCache) Shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shutdown = true
	c.houseKeeping.Stop()

	c.cache.Range(func(key, value interface{}) bool {
		entry := value.(*transportEntry)
		log.Debugf("Shutting down transport for %s is no longer in use", entry.localAddress)
		return true
	})
	c.cache = &sync.Map{}
}

func (c *HttpTransportCache) runTransportCleanupLoop() {
	doHousekeeping := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.shutdown {
			return
		}

		now := time.Now()
		var toRemove []transportKey
		c.cache.Range(func(key, value interface{}) bool {
			entry := value.(*transportEntry)
			if entry.inUseCount == 0 && now.Sub(entry.lastUsed) > c.idleTTL {
				toRemove = append(toRemove, key.(transportKey))
			}
			return true
		})
		for _, key := range toRemove {
			c.cache.Delete(key)
			log.Debugf("Removed idle transport for isolation key %q, proxy ID %q, local address %q", key.isolationKey, key.proxyId, key.localAddress)
		}
	}

	for range c.houseKeeping.C {
		doHousekeeping()
	}
}
