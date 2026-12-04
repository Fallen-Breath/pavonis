---
title: DiagnosticsConfig (诊断服务)
order: 7
---

# DiagnosticsConfig (诊断服务)

`diagnostics` 部分配置 Pavonis 的内部诊断服务，该服务在一个独立的端口上提供自检接口，与主代理服务分离。

## 服务内容

启用后，诊断服务在监听地址上提供：

- `/`：Pavonis 版本号
- `/metrics`：Prometheus 指标，默认开启，可通过 `metrics` 调整
- `/debug/pprof/`：Go pprof 性能分析，默认关闭，可通过 `pprof` 开启与调整

## 字段说明

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `enabled` | `bool` | `false` | 是否启用诊断服务 |
| `listen` | `string` | `127.0.0.1:6009` | 诊断服务的监听地址 |
| `metrics` | [`DiagnosticsMetricsConfig`](#diagnosticsmetricsconfig) | 见下方 | Prometheus 指标接口配置 |
| `pprof` | [`DiagnosticsPprofConfig`](#diagnosticspprofconfig) | 见下方 | Go pprof 性能分析接口配置 |

## DiagnosticsMetricsConfig

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `enabled` | `bool` | `true` | 是否启用 Prometheus 指标接口 |
| `path` | `string` | `/metrics` | 指标接口的精确请求路径，须以 `/` 开头且不能为 `/` |

## DiagnosticsPprofConfig

`pprof` 接口会暴露运行时与内存信息，采样也会带来额外开销，因此默认关闭。建议仅在排查问题时按需开启，并限制访问来源。

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `enabled` | `bool` | `false` | 是否启用 Go pprof 性能分析接口 |
| `path_prefix` | `string` | `/debug/pprof` | pprof 接口的路径前缀，须以 `/` 开头且不能带尾部 `/` |

开启后，pprof 索引页与各项分析端点挂载在 `<path_prefix>/` 下。同时启用 `metrics` 与 `pprof` 时，`metrics.path` 不能与 `pprof.path_prefix` 相同或位于其子路径下。

## 配置示例

### 启用诊断服务

默认仅开启 `metrics`，不开启 `pprof`：

```yaml
diagnostics:
  enabled: true
```

### 启用 pprof 并自定义路径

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

## 注意事项

如需在容器环境中访问诊断服务，可将监听地址改为 `0.0.0.0:6009`，并通过防火墙或网络策略限制访问。
