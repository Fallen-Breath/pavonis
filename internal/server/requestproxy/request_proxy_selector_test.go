package requestproxy

import (
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newTestProxySelector(t *testing.T, strategy Strategy, weights ...int64) *Pool {
	t.Helper()
	opts := Options{
		ConnectTimeout: time.Second,
		Block:          BlockOptions{FailureThreshold: 1, Cooldown: time.Hour, MaxCooldown: time.Hour},
	}
	pool := PoolOptions{Id: "test", Strategy: strategy}
	for i, weight := range weights {
		proxyUrl, err := url.Parse(fmt.Sprintf("http://proxy%d:8080", i))
		require.NoError(t, err)
		id := fmt.Sprintf("proxy%d", i)
		opts.Servers = append(opts.Servers, ServerOptions{Id: id, Url: proxyUrl})
		pool.Members = append(pool.Members, PoolMemberOptions{Server: id, Weight: weight})
	}
	opts.Pools = []PoolOptions{pool}
	pools, err := NewPools(opts)
	require.NoError(t, err)
	s, err := pools.Lookup("test")
	require.NoError(t, err)
	return s
}

func generateTestClientKeys(n int) []string {
	var keys []string
	for i := 0; i < n; i++ {
		keys = append(keys, fmt.Sprintf("ipv4$10.%d.%d.1", i/256, i%256))
	}
	return keys
}

func TestProxyPoolsShareBlockState(t *testing.T) {
	pools, err := NewPools(Options{
		Servers: []ServerOptions{
			{Id: "a", Url: &url.URL{Scheme: "http", Host: "a"}},
			{Id: "b", Url: &url.URL{Scheme: "http", Host: "b"}},
			{Id: "c", Url: &url.URL{Scheme: "http", Host: "c"}},
		},
		Pools: []PoolOptions{
			{Id: "first", Members: []PoolMemberOptions{{Server: "a"}, {Server: "b"}}},
			{Id: "second", Members: []PoolMemberOptions{{Server: "a"}, {Server: "c"}}},
		},
		Block: BlockOptions{FailureThreshold: 1, Cooldown: time.Minute, MaxCooldown: time.Minute},
	})
	require.NoError(t, err)
	first, err := pools.Lookup("first")
	require.NoError(t, err)
	second, err := pools.Lookup("second")
	require.NoError(t, err)

	now := time.Now()
	server := first.begin("").next(now)
	require.Equal(t, "a", server.id)
	require.Equal(t, "a", second.begin("").next(now).id)

	server.blockState.recordDialFailure(now, errors.New("dial failed"))
	require.Equal(t, "b", first.begin("").next(now).id)
	require.Equal(t, "c", second.begin("").next(now).id)

	afterCooldown := now.Add(2 * time.Minute)
	require.Equal(t, "a", first.begin("").next(afterCooldown).id)
	require.Equal(t, "a", second.begin("").next(afterCooldown).id)
}

func TestProxySelectorRandomFollowsWeights(t *testing.T) {
	s := newTestProxySelector(t, StrategyRandom, 3000, 1000)
	first := 0
	for i := 0; i < 10000; i++ {
		if s.begin("").next(time.Now()).id == "proxy0" {
			first++
		}
	}
	require.InDelta(t, 0.75, float64(first)/10000, 0.03)
}

func TestProxySelectorRandomFailoverFollowsRemainingWeights(t *testing.T) {
	s := newTestProxySelector(t, StrategyRandom, 4000, 3000, 1000)
	firstIsA, secondIsB := 0, 0
	for i := 0; i < 10000; i++ {
		selection := s.begin("")
		var tried []string
		for c := selection.next(time.Now()); c != nil; c = selection.next(time.Now()) {
			tried = append(tried, c.id)
		}
		require.ElementsMatch(t, []string{"proxy0", "proxy1", "proxy2"}, tried)
		if tried[0] == "proxy0" {
			firstIsA++
			if tried[1] == "proxy1" {
				secondIsB++
			}
		}
	}
	require.InDelta(t, 0.75, float64(secondIsB)/float64(firstIsA), 0.05)
}

func TestProxySelectorIpHashFollowsWeights(t *testing.T) {
	s := newTestProxySelector(t, StrategyIpHash, 3000, 1000)
	keys := generateTestClientKeys(10000)
	first := 0
	for _, key := range keys {
		if s.begin(key).next(time.Now()).id == "proxy0" {
			first++
		}
	}
	require.InDelta(t, 0.75, float64(first)/float64(len(keys)), 0.03)
}

func TestProxySelectorIpHashBlockedProxyKeepsClientOrder(t *testing.T) {
	s := newTestProxySelector(t, StrategyIpHash, 1000, 1000, 1000)
	keys := generateTestClientKeys(1000)
	// for clients preferring proxy 1, the proxy they fail over to within a request
	expected := make(map[string]string)
	for _, key := range keys {
		selection := s.begin(key)
		expected[key] = selection.next(time.Now()).id
		if expected[key] == "proxy1" {
			expected[key] = selection.next(time.Now()).id
		}
	}

	now := time.Now()
	s.members[1].server.blockState.recordDialFailure(now, errors.New("dial failed"))
	for _, key := range keys {
		require.Equal(t, expected[key], s.begin(key).next(now).id)
	}
}
