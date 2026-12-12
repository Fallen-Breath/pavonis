package testutils

import (
	"net/http"
	"testing"
	"time"

	"github.com/Fallen-Breath/pavonis/internal/config"
	"github.com/Fallen-Breath/pavonis/internal/server/common"
	servercontext "github.com/Fallen-Breath/pavonis/internal/server/context"
	"github.com/Fallen-Breath/pavonis/internal/server/handler"
)

// NewRequestHelper creates the real request helper with production defaults and
// registers its cleanup on the current test.
func NewRequestHelper(t testing.TB) *common.RequestHelper {
	t.Helper()
	mode := config.SiteModeSpeedTest
	cfg := &config.Config{Sites: []*config.SiteConfig{{Id: "test", Mode: &mode, Host: config.SiteHosts{"*"}}}}
	if err := cfg.Init(); err != nil {
		t.Fatalf("init test config: %v", err)
	}
	factory, err := common.NewRequestHelperFactory(cfg)
	if err != nil {
		t.Fatalf("create test request helper factory: %v", err)
	}
	t.Cleanup(factory.Shutdown)
	helper, err := factory.NewRequestHelper(cfg.Sites[0])
	if err != nil {
		t.Fatalf("create test request helper: %v", err)
	}
	return helper
}

// NewRequestHelperWithTransport is like NewRequestHelper, but sends all upstream requests via the given transport
func NewRequestHelperWithTransport(t testing.TB, transport http.RoundTripper) *common.RequestHelper {
	return NewRequestHelper(t).WithTransportOverride(transport)
}

func NewSiteInfo(id string, mode config.SiteMode, pathPrefix, selfURL string) *handler.Info {
	site := &config.SiteConfig{
		Id: id, Mode: &mode, Host: config.SiteHosts{"*"},
		PathPrefix: pathPrefix, SelfUrl: selfURL,
	}
	return handler.NewSiteInfo(id, site, time.Hour)
}

func NewRequestContext() *servercontext.RequestContext {
	return servercontext.NewRequestContext("test", "127.0.0.1")
}
