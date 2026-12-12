package server

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fallen-Breath/pavonis/internal/config"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

const testEventuallyTimeout = 5 * time.Second
const testEventuallyTick = 10 * time.Millisecond

func requireEventuallyServed(t *testing.T, front *httptest.Server, destination *testDestination, via string) {
	t.Helper()
	require.Eventually(t, func() bool {
		if sendTestRequest(front, "") != http.StatusOK {
			return false
		}
		requests := destination.Requests()
		return len(requests) > 0 && requests[len(requests)-1].via == via
	}, testEventuallyTimeout, testEventuallyTick, "requests are not served via %q", via)
}

// requireServed requires that requests are served via the given proxy ("" for direct) from the first one on,
// and that each request reaches the destination exactly once
func requireServed(t *testing.T, front *httptest.Server, destination *testDestination, via string) {
	t.Helper()
	for i := 0; i < 5; i++ {
		received := len(destination.Requests())
		require.Equal(t, http.StatusOK, sendTestRequest(front, ""))
		requests := destination.Requests()
		require.Len(t, requests, received+1, "the request is not received exactly once")
		require.Equal(t, via, requests[len(requests)-1].via)
	}
}

func TestRequestProxySitePoolSelection(t *testing.T) {
	destination := startTestDestination(t)
	a := startTestForwardProxy(t, "a")
	b := startTestForwardProxy(t, "b")
	var cfg config.Config
	require.NoError(t, yaml.Unmarshal([]byte(fmt.Sprintf(`
request:
  proxy:
    default_pool: main
    servers:
      - {id: a, url: "%s"}
      - {id: b, url: "%s"}
    pools:
      - id: other
        servers: [{ref: b}]
      - id: main
        servers: [{ref: a}]
sites:
  - mode: http
    host: default.test
    settings: {destination: "%[3]s", redirect_action: none}
  - mode: http
    host: other.test
    request_proxy_pool: other
    settings: {destination: "%[3]s", redirect_action: none}
  - mode: http
    host: direct.test
    request_proxy_pool: direct
    settings: {destination: "%[3]s", redirect_action: none}
`, a.URL, b.URL, destination.URL)), &cfg))
	require.NoError(t, cfg.Init())
	s, err := NewPavonisServer(&cfg)
	require.NoError(t, err)
	defer s.Shutdown()

	for _, tc := range []struct{ host, via string }{
		{"default.test", "a"},
		{"other.test", "b"},
		{"direct.test", ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "/hello", nil)
		r.Host = tc.host
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, tc.host)
		require.Equal(t, tc.via, destination.requireLastRequest(t).via, tc.host)
	}
}

func TestRequestProxyBlobPoolSelection(t *testing.T) {
	destination := startTestDestination(t)
	a := startTestForwardProxy(t, "a")
	b := startTestForwardProxy(t, "b")
	var cfg config.Config
	require.NoError(t, yaml.Unmarshal([]byte(fmt.Sprintf(`
request:
  proxy:
    servers:
      - {id: a, url: "%s"}
      - {id: b, url: "%s"}
    pools:
      - {id: main, servers: [{ref: a}]}
      - {id: blobs, servers: [{ref: b}]}
sites:
  - mode: container_registry_single
    host: single.test
    self_url: https://single.test
    request_proxy_pool: main
    settings:
      upstream_v2_url: "%[3]s/v2"
      allow_push: true
      blob_proxy_pool: direct
  - mode: container_registry_single
    host: inherit.test
    self_url: https://inherit.test
    request_proxy_pool: main
    settings: {upstream_v2_url: "%[3]s/v2"}
  - mode: container_registry_any
    host: any.test
    self_url: https://any.test
    request_proxy_pool: main
    settings: {blob_proxy_pool: blobs}
`, a.URL, b.URL, destination.URL)), &cfg))
	require.NoError(t, cfg.Init())
	s, err := NewPavonisServer(&cfg)
	require.NoError(t, err)
	defer s.Shutdown()

	for _, tc := range []struct{ host, method, path, via string }{
		{"single.test", http.MethodGet, "/v2/org/image/manifests/latest", "a"},
		{"single.test", http.MethodGet, "/v2/org/image/blobs/sha256:abc", ""},
		{"single.test", http.MethodPatch, "/v2/org/image/blobs/uploads/id", ""},
		{"inherit.test", http.MethodGet, "/v2/org/image/blobs/sha256:abc", "a"},
	} {
		before := len(destination.Requests())
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Host = tc.host
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, tc.path)
		require.Len(t, destination.Requests(), before+1, tc.path)
		require.Equal(t, tc.via, destination.requireLastRequest(t).via, tc.path)
	}

	// Any-registry requests use HTTPS. The proxy receives CONNECT before TLS verification fails.
	registry := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(registry.Close)
	for _, tc := range []struct {
		path  string
		proxy *testForwardProxy
	}{
		{"/org/image/manifests/latest", a},
		{"/org/image/blobs/sha256:abc", b},
	} {
		before := len(tc.proxy.Requests())
		r := httptest.NewRequest(http.MethodGet, "/v2/"+registry.Listener.Addr().String()+tc.path, nil)
		r.Host = "any.test"
		s.ServeHTTP(httptest.NewRecorder(), r)
		require.Len(t, tc.proxy.Requests(), before+1, tc.path)
		require.Equal(t, http.MethodConnect, tc.proxy.requireLastRequest(t).method, tc.path)
	}
}

func TestRequestProxyPrefersFirstServer(t *testing.T) {
	destination := startTestDestination(t)
	p1 := startTestForwardProxy(t, "p1")
	p2 := startTestForwardProxy(t, "p2")
	front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: %s
  - id: p2
    url: %s
`, p1.URL, p2.URL), destination.URL)

	requireServed(t, front, destination, "p1")
	require.Empty(t, p2.Requests())
}

func TestRequestProxyFailsOverToNextServer(t *testing.T) {
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		t.Run(scheme, func(t *testing.T) {
			destination := startTestDestination(t)
			p2 := startTestForwardProxy(t, "p2")
			front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: %s://%s
  - id: p2
    url: %s
`, scheme, findUnusedLocalAddr(t), p2.URL), destination.URL)

			requireServed(t, front, destination, "p2")
		})
	}
}

func TestRequestProxyFailsOverInPriorityOrder(t *testing.T) {
	destination := startTestDestination(t)
	p3 := startTestForwardProxy(t, "p3")
	p4 := startTestForwardProxy(t, "p4")
	front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}, {ref: p3}, {ref: p4}]
servers:
  - id: p4
    url: %s
  - id: p3
    url: %s
  - id: p2
    url: http://%s
  - id: p1
    url: http://%s
`, p4.URL, p3.URL, findUnusedLocalAddr(t), findUnusedLocalAddr(t)), destination.URL)

	requireServed(t, front, destination, "p3")
	require.Empty(t, p4.Requests())
}

func TestRequestProxyFailsOverForHTTPSDestination(t *testing.T) {
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(destination.Close)
	p2 := startTestForwardProxy(t, "p2")
	front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: http://%s
  - id: p2
    url: %s
`, findUnusedLocalAddr(t), p2.URL), destination.URL)

	// the request itself fails, since pavonis does not trust the test certificate of the destination,
	// but the CONNECT request to the proxy has been sent before that
	sendTestRequest(front, "")

	requests := p2.Requests()
	require.Len(t, requests, 1)
	require.Equal(t, http.MethodConnect, requests[0].method)
}

func TestRequestProxyKeepsRequestBodyIntact(t *testing.T) {
	destination := startTestDestination(t)
	p2 := startTestForwardProxy(t, "p2")
	front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: http://%s
  - id: p2
    url: %s
`, findUnusedLocalAddr(t), p2.URL), destination.URL)

	// whether a failed request is sent again is not specified here,
	// but a request must never reach the destination more than once, or with a broken body
	served := 0
	for i := 0; i < 10; i++ {
		body := fmt.Sprintf("request body %d", i)
		if sendTestBodyRequest(front, body) == http.StatusOK {
			served++
			require.Equal(t, body, destination.requireLastRequest(t).body)
		}
		require.Len(t, destination.Requests(), served)
	}
}

func TestRequestProxySkipsBlockedServer(t *testing.T) {
	destination := startTestDestination(t)
	p2 := startTestForwardProxy(t, "p2")
	front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: http://%s
  - id: p2
    url: %s
block:
  failure_threshold: 1
  cooldown: 1h
  max_cooldown: 1h
`, findUnusedLocalAddr(t), p2.URL), destination.URL)

	requireServed(t, front, destination, "p2")

	// the first server is blocked now, so it is not even tried
	for i := 0; i < 5; i++ {
		body := fmt.Sprintf("request body %d", i)
		require.Equal(t, http.StatusOK, sendTestBodyRequest(front, body))
		got := destination.requireLastRequest(t)
		require.Equal(t, "p2", got.via)
		require.Equal(t, body, got.body)
	}
}

func TestRequestProxyReturnsToRecoveredServer(t *testing.T) {
	destination := startTestDestination(t)
	p1Addr := findUnusedLocalAddr(t)
	p2 := startTestForwardProxy(t, "p2")
	front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: http://%s
  - id: p2
    url: %s
block:
  failure_threshold: 1
  cooldown: 100ms
  max_cooldown: 100ms
`, p1Addr, p2.URL), destination.URL)

	requireServed(t, front, destination, "p2")

	listener, err := net.Listen("tcp", p1Addr)
	require.NoError(t, err)
	startTestForwardProxyOn(t, "p1", listener)

	requireEventuallyServed(t, front, destination, "p1")
	requireServed(t, front, destination, "p1")
}

func TestRequestProxyDirectFallback(t *testing.T) {
	t.Run("enabled", func(t *testing.T) {
		destination := startTestDestination(t)
		front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    direct_fallback: true
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: http://%s
  - id: p2
    url: http://%s
`, findUnusedLocalAddr(t), findUnusedLocalAddr(t)), destination.URL)

		requireServed(t, front, destination, "")
	})

	t.Run("disabled", func(t *testing.T) {
		destination := startTestDestination(t)
		front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: http://%s
  - id: p2
    url: http://%s
block:
  failure_threshold: 1
  cooldown: 1h
  max_cooldown: 1h
`, findUnusedLocalAddr(t), findUnusedLocalAddr(t)), destination.URL)

		for i := 0; i < 10; i++ {
			require.NotEqual(t, http.StatusOK, sendTestRequest(front, ""))
		}
		require.Empty(t, destination.Requests(), "destination is reached without any proxy")
	})
}

func TestRequestProxyOnlyConnectionFailuresTriggerFailover(t *testing.T) {
	httpDestination := startTestDestination(t).URL
	httpsDestination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(httpsDestination.Close)

	startBadGatewayProxy := func(t *testing.T) (string, *atomic.Int32) { return startTestStatusProxy(t, http.StatusBadGateway) }
	for _, tc := range []struct {
		name        string
		startProxy  func(t *testing.T) (string, *atomic.Int32)
		destination string
	}{
		{"error response", startBadGatewayProxy, httpDestination},
		{"rejected CONNECT", startBadGatewayProxy, httpsDestination.URL},
		{"connection closed", startTestClosingProxy, httpDestination},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badProxy, badProxyConnections := tc.startProxy(t)
			p2 := startTestForwardProxy(t, "p2")
			front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: %s
  - id: p2
    url: %s
block:
  failure_threshold: 1
  cooldown: 1h
  max_cooldown: 1h
`, badProxy, p2.URL), tc.destination)

			for i := 0; i < 10; i++ {
				sendTestRequest(front, "")
			}
			require.NotZero(t, badProxyConnections.Load(), "the first proxy is not used")
			require.Empty(t, p2.Requests(), "failed over to the next proxy")
		})
	}
}

func TestRequestProxyProxyProtocolFollowsSelectedServer(t *testing.T) {
	for _, tc := range []struct {
		name          string
		proxyProtocol string
		wantVersion   byte
	}{
		{name: "next server has its own version", proxyProtocol: "v1", wantVersion: 1},
		{name: "next server has it disabled", proxyProtocol: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			destination := startTestDestination(t)
			p2 := startTestForwardProxy(t, "p2")
			front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: http://%s
    proxy_protocol: v2
  - id: p2
    url: %s
    proxy_protocol: %s
`, findUnusedLocalAddr(t), p2.URL, tc.proxyProtocol), destination.URL)

			requireServed(t, front, destination, "p2")
			for _, req := range p2.Requests() {
				if tc.wantVersion == 0 {
					require.Nil(t, req.proxyHeader)
				} else {
					require.NotNil(t, req.proxyHeader)
					require.Equal(t, tc.wantVersion, req.proxyHeader.Version)
				}
			}
		})
	}

	t.Run("direct", func(t *testing.T) {
		destination := startTestDestination(t)
		front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    direct_fallback: true
    servers: [{ref: p1}]
servers:
  - id: p1
    url: http://%s
    proxy_protocol: v2
`, findUnusedLocalAddr(t)), destination.URL)

		requireServed(t, front, destination, "")
		for _, req := range destination.Requests() {
			require.Nil(t, req.proxyHeader)
		}
	})
}

func TestRequestProxyIpHashUsesClientSubnet(t *testing.T) {
	destination := startTestDestination(t)
	p1 := startTestForwardProxy(t, "p1")
	p2 := startTestForwardProxy(t, "p2")
	front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    strategy: ip_hash
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: %s
  - id: p2
    url: %s
`, p1.URL, p2.URL), destination.URL)

	used := make(map[string]bool)
	for i := 0; i < 20; i++ {
		var vias []string
		for _, client := range []string{fmt.Sprintf("2001:db8:%x::1", i), fmt.Sprintf("2001:db8:%x::ffff:2", i)} {
			for j := 0; j < 2; j++ {
				require.Equal(t, http.StatusOK, sendTestRequest(front, client))
				vias = append(vias, destination.requireLastRequest(t).via)
			}
		}
		require.Equal(t, []string{vias[0], vias[0], vias[0], vias[0]}, vias, "requests from the same /64 are served via different proxies")
		used[vias[0]] = true
	}
	require.Len(t, used, 2, "all clients are served via the same proxy")
}

func TestRequestProxyRandomUsesEveryServer(t *testing.T) {
	destination := startTestDestination(t)
	p1 := startTestForwardProxy(t, "p1")
	p2 := startTestForwardProxy(t, "p2")
	front := startTestPavonis(t, fmt.Sprintf(`
default_pool: main
pools:
  - id: main
    strategy: random
    servers: [{ref: p1}, {ref: p2}]
servers:
  - id: p1
    url: %s
  - id: p2
    url: %s
`, p1.URL, p2.URL), destination.URL)

	for i := 0; i < 50; i++ {
		require.Equal(t, http.StatusOK, sendTestRequest(front, ""))
	}
	require.NotEmpty(t, p1.Requests())
	require.NotEmpty(t, p2.Requests())
}
