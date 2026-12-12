package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func TestInitAppliesGlobalDefaults(t *testing.T) {
	mode := SiteModeSpeedTest
	cfg := &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}}}}
	require.NoError(t, cfg.Init())
	require.Equal(t, ":8009", *cfg.Server.Listen)
	require.Equal(t, 1024, *cfg.Server.MaxConnections)
	require.Equal(t, 15*time.Second, *cfg.Server.ReadHeaderTimeout)
	require.Equal(t, 30*time.Second, *cfg.Server.IdleTimeout)
	require.Equal(t, 64, *cfg.ResourceLimit.MaxConcurrent429Responses)
	require.Equal(t, time.Hour, *cfg.ResourceLimit.Global.RequestTimeout)
	require.Equal(t, 10240, *cfg.ResourceLimit.IdleClientCacheSize)
	require.Equal(t, int32(10), *cfg.Response.MaxRedirect)
	require.Equal(t, IpPoolStrategyNone, *cfg.Request.IpPool.DefaultStrategy)
	require.Empty(t, *cfg.Server.TrustedProxyHeaders)
}

func TestResolveRequestTimeout(t *testing.T) {
	cfg := ResourceLimitConfig{
		Global: ResourceQuotaConfig{RequestTimeout: ToPtr(4 * time.Hour)},
		Groups: []QuotaGroupConfig{
			{Id: "inherit"},
			{Id: "short", ResourceQuotaConfig: ResourceQuotaConfig{RequestTimeout: ToPtr(30 * time.Minute)}},
			{Id: "long", ResourceQuotaConfig: ResourceQuotaConfig{RequestTimeout: ToPtr(8 * time.Hour)}},
		},
	}
	for _, tc := range []struct {
		group string
		want  time.Duration
	}{
		{"inherit", 4 * time.Hour},
		{"short", 30 * time.Minute},
		{"long", 4 * time.Hour},
	} {
		require.Equal(t, tc.want, cfg.ResolveRequestTimeout(tc.group), tc.group)
	}
}

func TestInitAppliesRequestProxyDefaults(t *testing.T) {
	mode := SiteModeSpeedTest
	random := RequestProxyStrategyRandom
	cfg := &Config{
		Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}}},
		Request: &RequestConfig{Proxy: &RequestProxyConfig{
			Servers: []*RequestProxyServerConfig{{Id: "a", Url: "http://10.0.0.1:7890"}},
			Pools: []RequestProxyPoolConfig{
				{Id: "main", Servers: []RequestProxyPoolMemberConfig{{Ref: "a"}}},
				{Id: "weighted", Strategy: &random, Servers: []RequestProxyPoolMemberConfig{{Ref: "a"}}},
			},
		}},
	}
	require.NoError(t, cfg.Init())
	require.Equal(t, DirectProxyPool, *cfg.Request.Proxy.DefaultPool)
	require.Equal(t, RequestProxyStrategyByOrder, *cfg.Request.Proxy.Pools[0].Strategy)
	require.Equal(t, int64(1000), *cfg.Request.Proxy.Pools[1].Servers[0].Weight)
}

func TestConfigCountLimits(t *testing.T) {
	for _, field := range []string{
		"request:\n  proxy:\n    block:\n      failure_threshold",
		"response:\n  max_redirects",
	} {
		var cfg Config
		require.NoError(t, yaml.Unmarshal([]byte(field+": 2147483647"), &cfg), field)
		require.Error(t, yaml.Unmarshal([]byte(field+": 2147483648"), &cfg), field)
	}
}

func TestRequestProxyConfig(t *testing.T) {
	initYaml := func(proxyYaml string) error {
		var cfg Config
		proxyYaml = "    " + strings.ReplaceAll(strings.TrimSpace(proxyYaml), "\n", "\n    ")
		if err := unmarshalStrict([]byte("sites:\n  - host: '*'\n    mode: speed_test\nrequest:\n  proxy:\n"+proxyYaml+"\n"), &cfg, "test config"); err != nil {
			return err
		}
		return cfg.Init()
	}

	const mainPool = "pools: [{id: main, servers: [{ref: a}]}]\n"
	const serverA = "servers: [{id: a, url: 'http://10.0.0.1:7890'}]\n"
	const singleProxy = mainPool + `servers:
  - id: a
    url: `
	for _, tc := range []struct {
		name      string
		proxyYaml string
	}{
		{"full", `
default_pool: main
servers:
  - id: a
    url: http://10.0.0.1:7890
    proxy_protocol: v2
  - id: b
    url: socks5://10.0.0.2:1080
    proxy_protocol: v1
  - id: c
    url: socks5h://10.0.0.3:1080
    proxy_protocol: none
pools:
  - id: main
    direct_fallback: true
    servers: [{ref: a}, {ref: b}, {ref: c}]
  - id: weighted
    strategy: random
    servers: [{ref: a, weight: 2000}, {ref: b}]
connect_timeout: 3s
block:
  failure_threshold: 5
  cooldown: 30s
  max_cooldown: 10m
`},
		{"minimal", singleProxy + "http://10.0.0.1:7890"},
		{"partial block", singleProxy + "http://10.0.0.1:7890\nblock:\n  cooldown: 1m"},
		{"https", singleProxy + "https://proxy.example:8443"},
		{"upper case scheme", singleProxy + "HTTP://10.0.0.1:7890"},
		{"ipv6", singleProxy + "socks5://[::1]:1080"},
		{"userinfo", singleProxy + "http://user:pass@10.0.0.1:7890"},
		{"no port", singleProxy + "http://proxy.example"},
	} {
		t.Run("accepts "+tc.name, func(t *testing.T) {
			require.NoError(t, initYaml(tc.proxyYaml))
		})
	}

	for _, tc := range []struct {
		name      string
		proxyYaml string
	}{
		{"missing scheme", singleProxy + "10.0.0.1:7890"},
		{"missing scheme with hostname", singleProxy + "localhost:7890"},
		{"empty scheme", singleProxy + "//10.0.0.1:7890"},
		{"unsupported scheme", singleProxy + "socks4://10.0.0.1:1080"},
		{"empty url", singleProxy + "''"},
		{"empty host", singleProxy + "http://:7890"},
		{"invalid proxy protocol", singleProxy + "http://10.0.0.1:7890\n    proxy_protocol: v3"},
		{"missing server id", mainPool + "servers: [{id: a, url: 'http://a'}, {url: 'http://b'}]"},
		{"duplicate server id", mainPool + "servers: [{id: a, url: 'http://a'}, {id: a, url: 'http://b'}]"},
		{"servers without pools", serverA},
		{"missing pool id", serverA + "pools: [{servers: [{ref: a}]}]"},
		{"reserved pool id", serverA + "pools: [{id: direct, servers: [{ref: a}]}]"},
		{"duplicate pool id", serverA + "pools: [{id: main, servers: [{ref: a}]}, {id: main, servers: [{ref: a}]}]"},
		{"empty pool", serverA + "pools: [{id: main, servers: []}]"},
		{"missing server ref", serverA + "pools: [{id: main, servers: [{}]}]"},
		{"unknown server ref", serverA + "pools: [{id: main, servers: [{ref: b}]}]"},
		{"duplicate server ref", serverA + "pools: [{id: main, servers: [{ref: a}, {ref: a}]}]"},
		{"weight with by_order", serverA + "pools: [{id: main, strategy: by_order, servers: [{ref: a, weight: 1}]}]"},
		{"zero weight", serverA + "pools: [{id: main, strategy: random, servers: [{ref: a, weight: 0}]}]"},
		{"unknown default pool", serverA + mainPool + "default_pool: missing"},
		{"zero connect timeout", singleProxy + "http://10.0.0.1:7890\nconnect_timeout: 0s"},
		{"negative connect timeout", singleProxy + "http://10.0.0.1:7890\nconnect_timeout: -1s"},
		{"zero failure threshold", singleProxy + "http://10.0.0.1:7890\nblock:\n  failure_threshold: 0"},
		{"zero cooldown", singleProxy + "http://10.0.0.1:7890\nblock:\n  cooldown: 0s"},
		{"max cooldown less than cooldown", singleProxy + "http://10.0.0.1:7890\nblock:\n  cooldown: 1m\n  max_cooldown: 30s"},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			require.Error(t, initYaml(tc.proxyYaml))
		})
	}

	for _, url := range []string{"http://proxy.test?token=a", "http://proxy.test#fragment"} {
		t.Run("rejects "+url, func(t *testing.T) {
			require.ErrorContains(t, initYaml(singleProxy+url), "request.proxy.servers[0].url")
		})
	}

	for _, url := range []string{"socks4://user:s3cret@10.0.0.1:1080", "http://user:s3cret@:7890", "http://user:s3cret@proxy.test/%zz"} {
		t.Run("hides password "+url, func(t *testing.T) {
			err := initYaml(singleProxy + url)
			require.ErrorContains(t, err, "request.proxy.servers[0].url")
			require.NotContains(t, err.Error(), "s3cret")
		})
	}
}

func TestInitFinalizesSettingsForEverySiteMode(t *testing.T) {
	cases := []struct {
		name string
		mode SiteMode
		want interface{}
	}{
		{"registry single", SiteModeContainerRegistrySingle, &ContainerRegistrySingleSiteSettings{}},
		{"registry any", SiteModeContainerRegistryAny, &ContainerRegistryAnySiteSettings{}},
		{"github", SiteModeGithub, &GithubSiteSettings{}},
		{"huggingface", SiteModeHuggingFace, &HuggingFaceSiteSettings{}},
		{"http", SiteModeHttp, &HttpSiteSettings{}},
		{"any", SiteModeAnyUrl, &AnyUrlSiteSettings{}},
		{"npm", SiteModeNpm, &NpmSiteSettings{}},
		{"pypi", SiteModePypi, &PypiSiteSettings{}},
		{"speed test", SiteModeSpeedTest, &SpeedTestSiteSettings{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode := tc.mode
			cfg := &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}}}}
			if mode == SiteModeContainerRegistrySingle || mode == SiteModeContainerRegistryAny || mode == SiteModeHuggingFace || mode == SiteModeNpm {
				cfg.Sites[0].SelfUrl = "https://proxy.example.test"
			}
			if mode == SiteModeHttp {
				cfg.Sites[0].Settings = &HttpSiteSettings{Destination: "https://upstream.example.test"}
			}
			require.NoError(t, cfg.Init())
			require.IsType(t, tc.want, cfg.Sites[0].Settings)
		})
	}
}

func TestInitAppliesSiteDefaults(t *testing.T) {
	mode := SiteModeContainerRegistrySingle
	pypiMode := SiteModePypi
	speedMode := SiteModeSpeedTest
	httpMode := SiteModeHttp
	anyMode := SiteModeAnyUrl
	cfg := &Config{Sites: []*SiteConfig{
		{Mode: &mode, Host: SiteHosts{"docker.example"}, SelfUrl: "https://docker.example"},
		{Mode: &pypiMode, Host: SiteHosts{"pypi.example"}},
		{Mode: &speedMode, Host: SiteHosts{"speed.example"}},
		{Mode: &httpMode, Host: SiteHosts{"http.example"}, Settings: &HttpSiteSettings{Destination: "https://upstream.example"}},
		{Mode: &anyMode, Host: SiteHosts{"any.example"}},
		{Mode: ToPtr(SiteModeNpm), Host: SiteHosts{"npm.example"}, SelfUrl: "https://npm.example"},
	}}
	require.NoError(t, cfg.Init())
	registry := cfg.Sites[0].Settings.(*ContainerRegistrySingleSiteSettings)
	require.Equal(t, "https://registry.hub.docker.com/v2", *registry.UpstreamV2Url)
	require.False(t, *registry.AllowPush)
	require.False(t, *registry.AllowList)
	pypi := cfg.Sites[1].Settings.(*PypiSiteSettings)
	require.Equal(t, "https://pypi.org/simple", *pypi.UpstreamSimpleUrl)
	require.Equal(t, "https://files.pythonhosted.org", *pypi.UpstreamFilesUrl)
	speed := cfg.Sites[2].Settings.(*SpeedTestSiteSettings)
	require.Equal(t, int64(1<<30), *speed.MaxDownloadBytes)
	require.Equal(t, int64(1<<30), *speed.MaxUploadBytes)
	require.Equal(t, RedirectActionRewriteOrFollow, *cfg.Sites[3].Settings.(*HttpSiteSettings).RedirectAction)
	require.Equal(t, []string{"GET", "HEAD"}, cfg.Sites[4].Settings.(*AnyUrlSiteSettings).AllowedMethods)
	npm := cfg.Sites[5].Settings.(*NpmSiteSettings)
	require.Equal(t, "https://registry.npmjs.org", *npm.UpstreamRegistryUrl)
	require.False(t, npm.AllowSearch)
	require.True(t, *npm.AllowAudit)
}

func TestInitAppliesNpmSettings(t *testing.T) {
	var cfg Config
	require.NoError(t, yaml.Unmarshal([]byte(`
sites:
  - mode: npm
    host: mirror.test
    self_url: https://mirror.test
    settings:
      upstream_registry_url: https://registry.test/packages/
      allow_audit: false
      allow_search: true
`), &cfg))
	require.NoError(t, cfg.Init())
	settings := cfg.Sites[0].Settings.(*NpmSiteSettings)
	require.Equal(t, "https://registry.test/packages", *settings.UpstreamRegistryUrl)
	require.False(t, *settings.AllowAudit)
	require.True(t, settings.AllowSearch)
}

func TestInitGeneratesUniqueSiteIds(t *testing.T) {
	mode := SiteModeSpeedTest
	cfg := &Config{Sites: []*SiteConfig{
		{Id: "site0", Mode: &mode, Host: SiteHosts{"a.example"}},
		{Mode: &mode, Host: SiteHosts{"b.example"}},
	}}
	require.NoError(t, cfg.Init())
	require.Equal(t, "site0", cfg.Sites[0].Id)
	require.Equal(t, "site1", cfg.Sites[1].Id)
}

func TestInitRejectsInvalidSiteValues(t *testing.T) {
	t.Run("incomplete percent escape in site prefix", func(t *testing.T) {
		mode := SiteModeSpeedTest
		cfg := &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, PathPrefix: "/bad%"}}}
		require.Error(t, cfg.Init())
	})

	tests := []struct {
		name string
		cfg  *Config
		want string
	}{
		{"empty TLS certificates", &Config{Server: &ServerConfig{TLS: &ServerTLSConfig{}}}, "server.tls.certificates"},
		{"missing TLS certificate path", &Config{Server: &ServerConfig{TLS: &ServerTLSConfig{Certificates: []TLSCertificateConfig{{KeyFile: "key.pem"}}}}}, "cert_file"},
		{"missing TLS key path", &Config{Server: &ServerConfig{TLS: &ServerTLSConfig{Certificates: []TLSCertificateConfig{{CertFile: "cert.pem"}}}}}, "key_file"},
		{"zero connections", &Config{Server: &ServerConfig{MaxConnections: ToPtr(0)}}, "server.max_connections"},
		{"zero read header timeout", &Config{Server: &ServerConfig{ReadHeaderTimeout: ToPtr(time.Duration(0))}}, "server.read_header_timeout"},
		{"negative idle timeout", &Config{Server: &ServerConfig{IdleTimeout: ToPtr(-time.Second)}}, "server.idle_timeout"},
		{"zero concurrent 429 responses", &Config{ResourceLimit: &ResourceLimitConfig{MaxConcurrent429Responses: ToPtr(0)}}, "resource_limit.max_concurrent_429_responses"},
		{"bad trusted proxy", &Config{Server: &ServerConfig{TrustedProxyIps: ToPtr([]string{"bad"})}}, "TrustedProxyIps"},
		{"bad request rate limit", &Config{ResourceLimit: &ResourceLimitConfig{
			Global: ResourceQuotaConfig{PerClient: ClientQuotaConfig{RequestPerSecond: ToPtr(0.0)}},
		}}, "cannot <= 0"},
		{"ip pool without subnet", &Config{Request: &RequestConfig{IpPool: &IpPoolConfig{Enabled: true}}}, "no subnets"},
		{"unknown site proxy pool", &Config{Sites: []*SiteConfig{{
			Mode: ToPtr(SiteModeSpeedTest), Host: SiteHosts{"*"}, RequestProxyPool: ToPtr("missing"),
		}}}, "sites[0].request_proxy_pool"},
		{"unknown single registry blob proxy pool", &Config{Sites: []*SiteConfig{{
			Mode: ToPtr(SiteModeContainerRegistrySingle), Host: SiteHosts{"*"}, SelfUrl: "https://proxy.test",
			Settings: &ContainerRegistrySingleSiteSettings{BlobProxyPool: ToPtr("missing")},
		}}}, "sites[0].settings.blob_proxy_pool"},
		{"unknown any registry blob proxy pool", &Config{Sites: []*SiteConfig{{
			Mode: ToPtr(SiteModeContainerRegistryAny), Host: SiteHosts{"*"}, SelfUrl: "https://proxy.test",
			Settings: &ContainerRegistryAnySiteSettings{BlobProxyPool: ToPtr("missing")},
		}}}, "sites[0].settings.blob_proxy_pool"},
		{"npm missing self URL", &Config{Sites: []*SiteConfig{{Mode: ToPtr(SiteModeNpm), Host: SiteHosts{"*"}}}}, "self_url"},
		{"pypi half configured", func() *Config {
			mode := SiteModePypi
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &PypiSiteSettings{UpstreamSimpleUrl: ToPtr("https://a")}}}}
		}(), "not all-set"},
		{"root path prefix", func() *Config {
			mode := SiteModeSpeedTest
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, PathPrefix: "/"}}}
		}(), "pathPrefix"},
		{"path prefix with trailing slash", func() *Config {
			mode := SiteModeSpeedTest
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, PathPrefix: "/a/"}}}
		}(), "pathPrefix"},
		{"mapping path with trailing slash", func() *Config {
			mode := SiteModeHttp
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &HttpSiteSettings{
				Mappings: []*HttpSiteMapping{{Path: "/a/", Destination: "https://upstream.example"}},
			}}}}
		}(), "Mappings[0].Path"},
		{"relative path prefix", func() *Config {
			mode := SiteModeSpeedTest
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, PathPrefix: "api"}}}
		}(), "pathPrefix"},
		{"self url with path", func() *Config {
			mode := SiteModeSpeedTest
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, SelfUrl: "https://proxy.example/base"}}}
		}(), "path is not allowed"},
		{"upstream url with trailing slash", func() *Config {
			mode := SiteModePypi
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &PypiSiteSettings{
				UpstreamSimpleUrl: ToPtr("https://pypi.example/simple/"), UpstreamFilesUrl: ToPtr("https://files.example"),
			}}}}
		}(), "trailing '/' is not allowed"},
		{"auth without users", func() *Config {
			mode := SiteModeAnyUrl
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &AnyUrlSiteSettings{Auth: &ClientAuthConfig{Enabled: true}}}}}
		}(), "has no users"},
		{"bad any_url domain rule", func() *Config {
			mode := SiteModeAnyUrl
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &AnyUrlSiteSettings{DomainWhitelist: []string{"a.*.example.com"}}}}}
		}(), "DomainWhitelist[0]"},
		{"nil body rewrite", func() *Config {
			mode := SiteModeHttp
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &HttpSiteSettings{
				Destination: "https://upstream.example", BodyRewrites: []*HttpSiteBodyRewrite{nil},
			}}}}
		}(), "BodyRewrites[0] is nil"},
		{"body rewrite path with trailing slash", func() *Config {
			mode := SiteModeHttp
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &HttpSiteSettings{
				Destination: "https://upstream.example", BodyRewrites: []*HttpSiteBodyRewrite{{Paths: []string{"/a/"}}},
			}}}}
		}(), "BodyRewrites[0].Paths[0]"},
		{"body rewrite empty JSON path list", func() *Config {
			mode := SiteModeHttp
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &HttpSiteSettings{
				Destination: "https://upstream.example", BodyRewrites: []*HttpSiteBodyRewrite{{JsonPaths: []string{}}},
			}}}}
		}(), "BodyRewrites[0].JsonPaths"},
		{"body rewrite invalid JSON path", func() *Config {
			mode := SiteModeHttp
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &HttpSiteSettings{
				Destination: "https://upstream.example", BodyRewrites: []*HttpSiteBodyRewrite{{JsonPaths: []string{"url", "a..b"}}},
			}}}}
		}(), "BodyRewrites[0].JsonPaths[1]"},
		{"body rewrite bad content type", func() *Config {
			mode := SiteModeHttp
			return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &HttpSiteSettings{
				Destination: "https://upstream.example", BodyRewrites: []*HttpSiteBodyRewrite{{ContentTypes: []string{"text"}}},
			}}}}
		}(), "BodyRewrites[0].ContentTypes[0]"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { require.ErrorContains(t, tc.cfg.Init(), tc.want) })
	}
}

func TestInitRejectsInvalidPypiPackageNames(t *testing.T) {
	for _, tc := range []struct {
		field    string
		settings PypiSiteSettings
	}{
		{"packages_whitelist", PypiSiteSettings{PackagesWhitelist: []string{"foo-*"}}},
		{"packages_blacklist", PypiSiteSettings{PackagesBlacklist: []string{"foo-*"}}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			mode := SiteModePypi
			cfg := &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: &tc.settings}}}
			err := cfg.Init()
			require.ErrorContains(t, err, tc.field)
			require.ErrorContains(t, err, "foo-*")
		})
	}
}

func TestInitValidatesStaticFiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "index.html")
	require.NoError(t, os.WriteFile(file, []byte("hi"), 0o644))
	newConfig := func(staticFiles ...*StaticFileConfig) *Config {
		mode := SiteModeSpeedTest
		return &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, StaticFiles: staticFiles}}}
	}

	t.Run("accepted", func(t *testing.T) {
		require.NoError(t, newConfig(
			&StaticFileConfig{Path: "/", File: file},
			&StaticFileConfig{Path: "/dir/", Content: ToPtr("x")},
			&StaticFileConfig{Path: "/empty", Content: ToPtr("")},
		).Init())
	})

	tests := []struct {
		name        string
		staticFiles []*StaticFileConfig
		want        string
	}{
		{"path with query", []*StaticFileConfig{{Path: "/a?b", Content: ToPtr("x")}}, "StaticFiles[0].Path"},
		{"duplicate path", []*StaticFileConfig{{Path: "/a", Content: ToPtr("x")}, {Path: "/a", Content: ToPtr("y")}}, "StaticFiles[1].Path"},
		{"both file and content", []*StaticFileConfig{{Path: "/a", File: file, Content: ToPtr("x")}}, "StaticFiles[0]"},
		{"neither file nor content", []*StaticFileConfig{{Path: "/a"}}, "StaticFiles[0]"},
		{"file is a directory", []*StaticFileConfig{{Path: "/a", File: t.TempDir()}}, "StaticFiles[0].File"},
		{"bad content type", []*StaticFileConfig{{Path: "/a", Content: ToPtr("x"), ContentType: "text/"}}, "StaticFiles[0].ContentType"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { require.ErrorContains(t, newConfig(tc.staticFiles...).Init(), tc.want) })
	}
}

func TestEnumAndHostsYamlParsing(t *testing.T) {
	var cfg Config
	err := yaml.Unmarshal([]byte("request:\n  ip_pool:\n    default_strategy: random\nsites:\n  - host: [a.example, b.example]\n    mode: http\n    settings:\n      destination: https://upstream.example\n      redirect_action: rewrite_only\n"), &cfg)
	require.NoError(t, err)
	require.NoError(t, cfg.Init())
	require.Equal(t, SiteHosts{"a.example", "b.example"}, cfg.Sites[0].Host)
	require.Equal(t, IpPoolStrategyRandom, *cfg.Request.IpPool.DefaultStrategy)
	require.Equal(t, RedirectActionRewriteOnly, *cfg.Sites[0].Settings.(*HttpSiteSettings).RedirectAction)

	var bad Config
	require.ErrorContains(t, yaml.Unmarshal([]byte("sites:\n  - host: x\n    mode: unknown\n"), &bad), "invalid site mode")
}

func TestInitAppliesHttpBodyRewriteDefaults(t *testing.T) {
	mode := SiteModeHttp
	settings := &HttpSiteSettings{
		Destination: "https://upstream.example",
		BodyRewrites: []*HttpSiteBodyRewrite{
			{},
			{ContentTypes: []string{"text/html"}},
			{JsonPaths: []string{"url"}},
		},
	}
	cfg := &Config{Sites: []*SiteConfig{{Mode: &mode, Host: SiteHosts{"*"}, Settings: settings}}}
	require.NoError(t, cfg.Init())
	require.Equal(t, []string{"text/*", "application/json", "application/javascript", "application/xml"}, settings.BodyRewrites[0].ContentTypes)
	require.Equal(t, []string{"text/html"}, settings.BodyRewrites[1].ContentTypes)
	require.Equal(t, []string{"application/json"}, settings.BodyRewrites[2].ContentTypes)
}

func TestValidateHttpUrl(t *testing.T) {
	origin := httpUrlRule{}
	path := httpUrlRule{allowPath: true}
	require.NoError(t, validateHttpUrl("https://example.test", origin))
	require.Error(t, validateHttpUrl("https://example.test/path", origin))
	require.NoError(t, validateHttpUrl("https://example.test/a%3Fb%23c", path))
	require.Error(t, validateHttpUrl("https://example.test/path/", path))
	require.NoError(t, validateHttpUrl("https://example.test/path/", httpUrlRule{allowPath: true, allowTrailingSlash: true}))

	query := httpUrlRule{allowPath: true, allowQuery: true}
	require.Error(t, validateHttpUrl("https://example.test/token?", path))
	require.NoError(t, validateHttpUrl("https://example.test/token?tenant=a", query))
	require.Error(t, validateHttpUrl("https://example.test/token?tenant=a#", query))

	for _, rawUrl := range []string{"https://user:s3cret@example.test", "https://user:s3cret@example.test/%zz"} {
		err := validateHttpUrl(rawUrl, origin)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "s3cret")
	}
}

func TestValidateMediaTypePattern(t *testing.T) {
	for _, pattern := range []string{"TEXT/Plain", "*/*"} {
		t.Run(pattern, func(t *testing.T) { require.NoError(t, validateMediaTypePattern(pattern)) })
	}
	for _, pattern := range []string{" text/plain ", "text", "*/plain"} {
		t.Run(pattern, func(t *testing.T) { require.Error(t, validateMediaTypePattern(pattern)) })
	}
}

func ToPtr[T any](v T) *T { return &v }

func TestYamlSiteSettingsAreFinalized(t *testing.T) {
	var cfg Config
	err := yaml.Unmarshal([]byte(strings.TrimSpace(`
sites:
  - host: example.test
    mode: speed_test
    settings:
      max_download_bytes: 123
`)), &cfg)
	require.NoError(t, err)
	require.NoError(t, cfg.Init())
	settings, ok := cfg.Sites[0].Settings.(*SpeedTestSiteSettings)
	require.True(t, ok)
	require.Equal(t, int64(123), *settings.MaxDownloadBytes)
	require.NotNil(t, settings.MaxUploadBytes)
}

func TestValidateUser(t *testing.T) {
	cases := []struct {
		name string
		user *User
		want string
	}{
		{"nil", nil, "userCfg is nil"},
		{"empty name", &User{Password: "secret"}, "name is empty"},
		{"empty password", &User{Name: "alice"}, "password is empty"},
		{"name dollar", &User{Name: "al$ice", Password: "secret"}, "illegal char"},
		{"name colon", &User{Name: "al:ice", Password: "secret"}, "illegal char"},
		{"password dollar", &User{Name: "alice", Password: "sec$ret"}, "illegal char"},
		{"password colon", &User{Name: "alice", Password: "sec:ret"}, "illegal char"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateUser(tc.user)
			require.ErrorContains(t, err, tc.want)
		})
	}

	require.NoError(t, ValidateUser(&User{Name: "alice", Password: "secret"}))
}

func writeFile(t *testing.T, path, content string) {
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestLoadConfigResolvesSiteReferences(t *testing.T) {
	t.Setenv(envVarConfigContent, "")
	require.NoError(t, os.Unsetenv(envVarConfigContent))
	configDir, workDir := t.TempDir(), t.TempDir()
	t.Chdir(workDir)
	writeFile(t, filepath.Join(workDir, "static/index.html"), "hi")

	const httpSite = `host: b.example
mode: http
static_files:
  - path: /
    file: static/index.html
settings:
  destination: https://upstream.example
`
	writeFile(t, filepath.Join(configDir, "sites/http.yml"), httpSite)
	writeFile(t, filepath.Join(configDir, "inline.yml"), "sites:\n  - "+strings.ReplaceAll(strings.TrimSpace(httpSite), "\n", "\n    ")+"\n  - host: a.example\n    mode: speed_test\n")
	writeFile(t, filepath.Join(configDir, "split.yml"), "sites:\n  - file: sites/http.yml\n  - host: a.example\n    mode: speed_test\n")

	inline, err := loadConfig(filepath.Join(configDir, "inline.yml"))
	require.NoError(t, err)
	split, err := loadConfig(filepath.Join(configDir, "split.yml"))
	require.NoError(t, err)
	require.Equal(t, inline.Sites, split.Sites)

	t.Run("absolute path", func(t *testing.T) {
		siteFile := filepath.Join(t.TempDir(), "site.yml")
		writeFile(t, siteFile, "host: c.example\nmode: speed_test\n")
		writeFile(t, filepath.Join(configDir, "absolute.yml"), fmt.Sprintf("sites:\n  - file: %q\n", siteFile))

		cfg, err := loadConfig(filepath.Join(configDir, "absolute.yml"))
		require.NoError(t, err)
		require.Equal(t, SiteHosts{"c.example"}, cfg.Sites[0].Host)
	})
}

func TestLoadConfigResolvesSiteReferencesFromWorkingDirWithEnvConfig(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)
	writeFile(t, filepath.Join(workDir, "site.yml"), "host: a.example\nmode: speed_test\n")
	t.Setenv(envVarConfigContent, "sites:\n  - file: site.yml\n")

	cfg, err := loadConfig(filepath.Join(t.TempDir(), "config.yml"))
	require.NoError(t, err)
	require.Equal(t, SiteHosts{"a.example"}, cfg.Sites[0].Host)
}

func TestSiteReferenceRejectsOtherFields(t *testing.T) {
	var cfg Config
	require.Error(t, unmarshalStrict([]byte("sites:\n  - file: site.yml\n    host: a.example\n"), &cfg, "test"))
}

func TestResolveReferencesRejectsNestedReference(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "outer.yml"), "file: inner.yml\n")
	writeFile(t, filepath.Join(dir, "inner.yml"), "host: a.example\nmode: speed_test\n")

	cfg := &Config{Sites: []*SiteConfig{{file: "outer.yml"}}}
	require.Error(t, cfg.resolveReferences(dir))
}

func TestResolveReferencesParsesSiteFileStrictly(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "site.yml"), "host: a.example\nmode: speed_test\nunknown: 1\n")

	cfg := &Config{Sites: []*SiteConfig{{file: "site.yml"}}}
	require.Error(t, cfg.resolveReferences(dir))
}
