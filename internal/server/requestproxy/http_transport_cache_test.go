package requestproxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var errDialRejected = errors.New("dial rejected")

func rejectAllDials(netip.AddrPort) error {
	return errDialRejected
}

func newTestTransportCache(t *testing.T, proxyOpts Options, poolId string) (*HttpTransportCache, *Pool) {
	t.Helper()
	pools, err := NewPools(proxyOpts)
	require.NoError(t, err)
	pool, err := pools.Lookup(poolId)
	require.NoError(t, err)
	cache := NewHttpTransportCache(16, time.Minute)
	t.Cleanup(cache.Shutdown)
	return cache, pool
}

func sendViaTransportCache(t *testing.T, cache *HttpTransportCache, pool *Pool, opts TransportOptions, target string) error {
	transport, release := cache.GetTransport(pool, opts)
	defer release()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	require.NoError(t, err)
	resp, err := transport.RoundTrip(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	return err
}

func TestTransportCacheCheckDirectDialAddrSeesResolvedAddr(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	require.NoError(t, err)
	target.Host = "localhost:" + target.Port()

	var dialed []netip.AddrPort
	cache, pool := newTestTransportCache(t, Options{}, "direct")
	err = sendViaTransportCache(t, cache, pool, TransportOptions{CheckDirectDialAddr: func(addr netip.AddrPort) error {
		dialed = append(dialed, addr)
		return errDialRejected
	}}, target.String())

	require.ErrorIs(t, err, errDialRejected)
	require.NotEmpty(t, dialed)
	for _, addr := range dialed {
		require.True(t, addr.Addr().IsLoopback(), addr.String())
	}
}

func TestTransportCacheIsolationKeyIsolatesConnections(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	cache, pool := newTestTransportCache(t, Options{}, "direct")
	require.NoError(t, sendViaTransportCache(t, cache, pool, TransportOptions{IsolationKey: "a"}, server.URL))
	require.ErrorIs(t, sendViaTransportCache(t, cache, pool, TransportOptions{IsolationKey: "b", CheckDirectDialAddr: rejectAllDials}, server.URL), errDialRejected)
}

func TestTransportCacheCheckDirectDialAddrSkipsRequestProxies(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer proxy.Close()
	proxyUrl, err := url.Parse(proxy.URL)
	require.NoError(t, err)

	cache, pool := newTestTransportCache(t, Options{
		Servers:        []ServerOptions{{Id: "a", Url: proxyUrl}},
		Pools:          []PoolOptions{{Id: "test", Members: []PoolMemberOptions{{Server: "a"}}}},
		ConnectTimeout: time.Second,
		Block:          BlockOptions{FailureThreshold: 1, Cooldown: time.Second, MaxCooldown: time.Second},
	}, "test")
	require.NoError(t, sendViaTransportCache(t, cache, pool, TransportOptions{CheckDirectDialAddr: rejectAllDials}, "http://example.com/"))
}
