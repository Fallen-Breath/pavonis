package common

import (
	"fmt"
	"github.com/Fallen-Breath/pavonis/internal/config"
	"github.com/Fallen-Breath/pavonis/internal/server/requestproxy"
	"github.com/Fallen-Breath/pavonis/internal/utils"
	log "github.com/sirupsen/logrus"
	"net/url"
	"time"
)

type requestHelperCommon struct {
	cfg            *config.Config
	ipPool         *utils.IpPool
	transportCache *requestproxy.HttpTransportCache
}

type RequestHelperFactory struct {
	requestHelperCommon
	proxyPools *requestproxy.Pools
}

func NewRequestHelperFactory(cfg *config.Config) (*RequestHelperFactory, error) {
	ipPoolCfg := cfg.Request.IpPool

	var ipPool *utils.IpPool = nil
	if ipPoolCfg.Enabled {
		if len(ipPoolCfg.Subnets) == 0 {
			log.Fatalf("IpPool has no subnet")
		}
		var err error
		ipPool, err = utils.NewIpPool(ipPoolCfg.Subnets)
		if err != nil {
			log.Fatalf("Failed to create ip pool: %v", err)
		}
	}

	proxyOpts, err := newRequestProxyOptions(cfg.Request.Proxy)
	if err != nil {
		return nil, err
	}

	pools, err := requestproxy.NewPools(proxyOpts)
	if err != nil {
		return nil, err
	}

	return &RequestHelperFactory{
		proxyPools: pools,
		requestHelperCommon: requestHelperCommon{
			cfg:            cfg,
			ipPool:         ipPool,
			transportCache: requestproxy.NewHttpTransportCache(1024, 60*time.Second),
		},
	}, nil
}

func newRequestProxyOptions(proxyCfg *config.RequestProxyConfig) (requestproxy.Options, error) {
	opts := requestproxy.Options{
		ConnectTimeout: *proxyCfg.ConnectTimeout,
		Block: requestproxy.BlockOptions{
			FailureThreshold: int(*proxyCfg.Block.FailureThreshold),
			Cooldown:         *proxyCfg.Block.Cooldown,
			MaxCooldown:      *proxyCfg.Block.MaxCooldown,
		},
	}
	for idx, server := range proxyCfg.Servers {
		proxyUrl, err := url.Parse(server.Url)
		if err != nil {
			return opts, fmt.Errorf("failed to parse proxy url #%d: %v", idx, err)
		}
		var version byte
		switch server.ProxyProtocol {
		case config.ProxyProtocolV1:
			version = 1
		case config.ProxyProtocolV2:
			version = 2
		}
		opts.Servers = append(opts.Servers, requestproxy.ServerOptions{
			Id:                   server.Id,
			Url:                  proxyUrl,
			ProxyProtocolVersion: version,
		})
	}
	for _, spec := range proxyCfg.Pools {
		pool := requestproxy.PoolOptions{Id: spec.Id, DirectFallback: spec.DirectFallback}
		switch *spec.Strategy {
		case config.RequestProxyStrategyByOrder:
			pool.Strategy = requestproxy.StrategyByOrder
		case config.RequestProxyStrategyRandom:
			pool.Strategy = requestproxy.StrategyRandom
		case config.RequestProxyStrategyIpHash:
			pool.Strategy = requestproxy.StrategyIpHash
		default:
			return opts, fmt.Errorf("unknown strategy %q for proxy pool %q", *spec.Strategy, spec.Id)
		}
		for _, member := range spec.Servers {
			m := requestproxy.PoolMemberOptions{Server: member.Ref}
			if member.Weight != nil {
				m.Weight = *member.Weight
			}
			pool.Members = append(pool.Members, m)
		}
		opts.Pools = append(opts.Pools, pool)
	}
	return opts, nil
}

func (f *RequestHelperFactory) NewRequestHelper(site *config.SiteConfig) (*RequestHelper, error) {
	ipPoolCfg := f.cfg.Request.IpPool

	ipPoolStrategy := config.IpPoolStrategyNone
	if ipPoolCfg.Enabled {
		ipPoolStrategy = *ipPoolCfg.DefaultStrategy
		if site.IpPoolStrategy != nil {
			ipPoolStrategy = *site.IpPoolStrategy
		}
	}

	poolId := f.cfg.Request.Proxy.DefaultPool
	if site.ProxyPool != nil {
		poolId = site.ProxyPool
	}
	pool, err := f.proxyPools.Lookup(*poolId)
	if err != nil {
		return nil, err
	}

	return &RequestHelper{
		requestHelperCommon: f.requestHelperCommon,
		siteId:              site.Id,
		proxyPool:           pool,
		lookupProxyPool:     f.proxyPools.Lookup,
		ipPoolStrategy:      ipPoolStrategy,
	}, nil
}

func (f *RequestHelperFactory) ReadRequestProxyBlockStates() map[string]requestproxy.DialFailureKind {
	return f.proxyPools.ReadRequestProxyBlockStates()
}

func (f *RequestHelperFactory) Shutdown() {
	f.transportCache.Shutdown()
}
