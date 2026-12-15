package requestproxy

import (
	"fmt"
	"time"
)

// Pools sharing a server also share its dial failure state.
type Pools struct {
	byId    map[string]*Pool
	servers map[string]*proxyCandidate
}

type Pool struct {
	strategy Strategy
	members  []poolMember
	direct   *proxyCandidate // nil if direct connections are not allowed
}

type poolMember struct {
	server *proxyCandidate
	weight int64
}

func NewPools(opts Options) (*Pools, error) {
	direct := &proxyCandidate{name: "<direct>", dialTimeout: 10 * time.Second}
	pools := &Pools{
		byId:    map[string]*Pool{"direct": {direct: direct}},
		servers: make(map[string]*proxyCandidate, len(opts.Servers)),
	}
	for _, server := range opts.Servers {
		name := fmt.Sprintf("%s (%s)", server.Id, server.Url.Redacted())
		pools.servers[server.Id] = &proxyCandidate{
			id:                   server.Id,
			name:                 name,
			proxyUrl:             server.Url,
			proxyProtocolVersion: server.ProxyProtocolVersion,
			dialTimeout:          opts.ConnectTimeout,
			blockState:           newProxyBlockState(name, opts.Block),
		}
	}
	for _, spec := range opts.Pools {
		pool := &Pool{strategy: spec.Strategy}
		if spec.DirectFallback {
			pool.direct = direct
		}
		for _, member := range spec.Members {
			server, ok := pools.servers[member.Server]
			if !ok {
				return nil, fmt.Errorf("proxy pool %q: unknown server %q", spec.Id, member.Server)
			}
			pool.members = append(pool.members, poolMember{server: server, weight: member.Weight})
		}
		if len(pool.members) == 0 {
			return nil, fmt.Errorf("proxy pool %q has no members", spec.Id)
		}
		pools.byId[spec.Id] = pool
	}
	return pools, nil
}

func (p *Pools) Lookup(id string) (*Pool, error) {
	pool, ok := p.byId[id]
	if !ok {
		return nil, fmt.Errorf("unknown request proxy pool %q", id)
	}
	return pool, nil
}

func (p *Pools) ReadRequestProxyBlockStates() map[string]DialFailureKind {
	now := time.Now()
	states := make(map[string]DialFailureKind, len(p.servers))
	for id, server := range p.servers {
		states[id] = server.blockState.getBlockKind(now)
	}
	return states
}

func (p *Pool) NeedsProxyProtocolAddrs() bool {
	for _, member := range p.members {
		if member.server.proxyProtocolVersion != 0 {
			return true
		}
	}
	return false
}
