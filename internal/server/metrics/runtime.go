package metrics

import (
	"github.com/Fallen-Breath/pavonis/internal/server/requestproxy"
	"github.com/prometheus/client_golang/prometheus"
)

var requestProxyBlocked = prometheus.NewDesc(
	"pavonis_request_proxy_blocked",
	"1 if this failure kind triggered the current request proxy block, 0 otherwise.",
	[]string{"proxy", "kind"}, nil,
)

type runtimeCollector struct {
	readRequestProxyBlockStates func() map[string]requestproxy.DialFailureKind
}

var _ prometheus.Collector = &runtimeCollector{}

// RegisterRuntimeMetrics adds metrics that read live server state to the default registry.
func RegisterRuntimeMetrics(readRequestProxyBlockStates func() map[string]requestproxy.DialFailureKind) (func(), error) {
	collector := &runtimeCollector{readRequestProxyBlockStates: readRequestProxyBlockStates}
	if err := prometheus.Register(collector); err != nil {
		return nil, err
	}
	return func() { prometheus.Unregister(collector) }, nil
}

func (c *runtimeCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- requestProxyBlocked
}

func (c *runtimeCollector) Collect(ch chan<- prometheus.Metric) {
	for id, blockedBy := range c.readRequestProxyBlockStates() {
		for _, kind := range [...]requestproxy.DialFailureKind{requestproxy.DialFailureConnect, requestproxy.DialFailureHandshake} {
			value := 0.0
			if blockedBy == kind {
				value = 1
			}
			ch <- prometheus.MustNewConstMetric(requestProxyBlocked, prometheus.GaugeValue, value, id, string(kind))
		}
	}
}
