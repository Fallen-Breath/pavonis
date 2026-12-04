---
title: DiagnosticsConfig
order: 7
---

# DiagnosticsConfig

The `diagnostics` section configures Pavonis's internal diagnostics service, which runs on a separate port and is isolated from the main proxy service.

## Provided Services

When enabled, the diagnostics service provides the following on its listen address:

- `/`: Pavonis version
- `/metrics`: Prometheus metrics, enabled by default and configurable via `metrics`
- `/debug/pprof/`: Go pprof profiling, disabled by default and configurable via `pprof`

## Fields

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | `bool` | `false` | Whether to enable the diagnostics service |
| `listen` | `string` | `127.0.0.1:6009` | Listen address for the diagnostics service |
| `metrics` | [`DiagnosticsMetricsConfig`](#diagnosticsmetricsconfig) | See below | Prometheus metrics endpoint configuration |
| `pprof` | [`DiagnosticsPprofConfig`](#diagnosticspprofconfig) | See below | Go pprof profiling endpoint configuration |

## DiagnosticsMetricsConfig

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | `bool` | `true` | Whether to enable the Prometheus metrics endpoint |
| `path` | `string` | `/metrics` | Exact request path for the metrics endpoint, must start with `/` and cannot be `/` |

## DiagnosticsPprofConfig

The `pprof` endpoints expose runtime and memory information, and profiling adds overhead, so it is disabled by default. Enable it only when troubleshooting and restrict who can reach it.

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | `bool` | `false` | Whether to enable the Go pprof profiling endpoints |
| `path_prefix` | `string` | `/debug/pprof` | Path prefix for pprof endpoints, must start with `/` and must not end with `/` |

When enabled, the pprof index and profiling endpoints are served under `<path_prefix>/`. When both `metrics` and `pprof` are enabled, `metrics.path` cannot equal `pprof.path_prefix` or fall under it.

## Configuration Examples

### Enable the Diagnostics Service

By default, only `metrics` is enabled and `pprof` remains disabled:

```yaml
diagnostics:
  enabled: true
```

### Enable pprof with Custom Paths

```yaml
diagnostics:
  enabled: true
  listen: 127.0.0.1:9090
  metrics:
    path: /internal/metrics
  pprof:
    enabled: true
    path_prefix: /internal/pprof
```

## Notes

In container environments where you need to access the diagnostics service, you can change the listen address to `0.0.0.0:6009` and restrict access via firewall or network policies.
