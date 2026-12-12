---
title: RequestConfig (出站请求设置)
order: 2
---

# RequestConfig (出站请求设置)

`request` 部分配置 Pavonis 向上游发出请求时的行为，包括请求代理、IP 池和请求头修改。

## 字段说明

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `proxy` | `RequestProxyConfig` | 见下方 | 上游请求的代理配置，默认直连。[详见下方](#requestproxyconfig-请求代理) |
| `ip_pool` | `IpPoolConfig` | 见下方 | IP 池配置，[详见下方](#ippoolconfig-ip-池) |
| `header` | `HeaderModificationConfig` | 见下方 | 出站请求头修改配置，[详见下方](#headermodificationconfig-请求头修改) |

---

## RequestProxyConfig (请求代理)

让上游请求经过代理服务器。先在 `servers` 中定义代理服务器，再在 `pools` 中组合成代理池并配置选择与回退策略。所有请求默认直连，通过 `default_pool` 或站点的 [`request_proxy_pool`](./sites) 指定要使用的代理池。

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `default_pool` | `string` | `direct` | 全局默认使用的代理池 `id`，填 `direct` 表示直连，可被站点的 `request_proxy_pool` 覆盖 |
| `servers` | [`[]RequestProxyServerConfig`](#requestproxyserverconfig) | `[]` | 代理服务器列表 |
| `pools` | [`[]RequestProxyPoolConfig`](#requestproxypoolconfig) | `[]` | 代理池列表 |
| `connect_timeout` | `duration` | `5s` | 连接代理服务器的超时时间 |
| `block` | [`RequestProxyBlockConfig`](#requestproxyblockconfig) | 见下方 | 暂时跳过不可用代理的规则 |

### RequestProxyServerConfig

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `id` | `string` | 必填 | 代理服务器唯一标识，供 `pools` 引用，也用于 `ip_hash` 分配客户端 |
| `url` | `string` | 必填 | 代理地址，例如 `http://127.0.0.1:7890`。scheme 必须是 `http`、`https`、`socks5`、`socks5h` 之一。认证信息可写成 `http://user:pass@host:port` |
| `proxy_protocol` | `ProxyProtocol` | `none` | 连接此代理时发送的 PROXY protocol 版本，用于传递客户端 IP。可选 `none`（关闭）、`v1`、`v2`。代理的端口须启用对应版本。直连时不会发送 |

### RequestProxyPoolConfig

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `id` | `string` | 必填 | 代理池唯一标识，不能使用保留名 `direct`，供 `default_pool` 和站点的 `request_proxy_pool` 引用 |
| `strategy` | `RequestProxyStrategy` | `by_order` | 从池内多个代理中选择的方式，见下方 |
| `direct_fallback` | `bool` | `false` | 池内所有代理都不可用时，是否改为直连 |
| `servers` | [`[]RequestProxyPoolMemberConfig`](#requestproxypoolmemberconfig) | 必填 | 池内使用的代理服务器列表 |

### RequestProxyPoolMemberConfig

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `ref` | `string` | 必填 | 引用的代理服务器 `id` |
| `weight` | `int64` | `1000` | 权重，须为正整数，仅用于 `random` 和 `ip_hash`。`by_order` 下不能配置此项 |

同一台代理服务器可以被多个代理池引用，在各池中独立设置顺序和权重，但其临时屏蔽状态在各池之间共享。

### 选择策略

| 值 | 说明 |
|----|------|
| `by_order` | 按池内 `servers` 的顺序，使用第一个可用的代理 |
| `random` | 每次请求按权重随机选一个代理 |
| `ip_hash` | 每个客户端按权重分配到一个代理，并固定使用它 |

`ip_hash` 按 IP 区分客户端，IPv6 客户端按 /64 子网区分。权重决定的是分配到各代理的客户端比例，不是流量比例，请求量大的客户端会让它所在的代理承担更多流量。某个代理不可用时，只有原本使用它的客户端会换到另一个代理，并固定使用这个代理，原代理恢复后它们会换回去。

### RequestProxyBlockConfig

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `failure_threshold` | `int32` | `3` | 连续连接失败多少次后屏蔽该代理 |
| `cooldown` | `duration` | `10s` | 代理第一次被屏蔽的时长 |
| `max_cooldown` | `duration` | `5m` | 屏蔽时长的上限 |

### 切换规则

请求按当前代理池的 `strategy` 从池内未被屏蔽的代理中选择。代理连续连接失败 `failure_threshold` 次后被屏蔽并跳过，对所有引用该代理的池同时生效。屏蔽结束后会重新尝试，此后每次失败都会使屏蔽时长翻倍，上限为 `max_cooldown`。池内所有代理都被屏蔽时，请求仍经由池内代理发送，除非启用了 `direct_fallback`，此时改为直连。

连接代理失败时，不带请求体的请求会按同一策略，从池内本次尚未尝试的代理中另选一个重新发送。池内没有其他可用代理时，若启用了 `direct_fallback`，则改为直连。带请求体的请求则直接返回错误。

只有连不上代理才计为失败，包括超过 `connect_timeout`。连接建立后代理返回的错误，例如 `407`、`502` 或拒绝 `CONNECT`，不影响代理的可用性。

---

## IpPoolConfig (IP 池)

允许 Pavonis 从指定的子网中选取出站 IP 地址。

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `enabled` | `bool` | `false` | 是否启用 IP 池 |
| `default_strategy` | `IpPoolStrategy` | `none` | 默认出站 IP 选取策略，可被站点级 `ip_pool_strategy` 覆盖 |
| `subnets` | `[]string` | `[]` | 出站 IP 的 CIDR 子网列表 |

**策略（strategy）枚举值：**

| 值 | 说明 |
|----|------|
| `none` | 使用系统默认出站 IP |
| `random` | 每次请求从池内随机选取一个 IP |
| `ip_hash` | 每个客户端固定使用同一个出站 IP |

---

## HeaderModificationConfig (请求头修改)

控制 Pavonis 向上游发送请求时的头部内容。

| 字段 | 类型 | 默认值 | 说明 |
|------|------|--------|------|
| `modify` | `map[string]string` | `{}` | 添加或覆盖指定请求头 |
| `delete` | `[]string` | 见下方 | 删除指定请求头 |

**`header.delete` 默认删除的头部（防止代理信息泄露给上游）：**

```yaml
# 通用反代头
- 'Via'
- 'X-Forwarded-For'
- 'X-Forwarded-Proto'
- 'X-Forwarded-Host'
# Cloudflare 相关头
- 'CDN-Loop'
- 'CF-Connecting-IP'
- 'CF-Connecting-IPv6'
- 'CF-EW-Via'
- 'CF-IPCountry'
- 'CF-Pseudo-IPv4'
- 'Cf-Ray'
- 'CF-Visitor'
- 'Cf-Warp-Tag-Id'
```

::: warning
显式配置 `header.delete` 会**完全替换**默认列表，而不是追加。如需保留默认删除行为并额外删除其他头部，需手动把默认列表也写进去。
:::

## 配置示例

### 使用请求代理

```yaml
request:
  proxy:
    default_pool: main
    servers:
      - id: local
        url: http://127.0.0.1:7890
    pools:
      - id: main
        servers:
          - ref: local
```

向代理传递客户端 IP 时，可配置 `proxy_protocol`。代理的接收端口须支持并启用对应版本的 PROXY protocol。

```yaml
request:
  proxy:
    default_pool: main
    servers:
      - id: local
        url: http://127.0.0.1:7890
        proxy_protocol: v2
    pools:
      - id: main
        servers:
          - ref: local
```

客户端按 IP 识别，识别方式见[服务器配置](./server)。

### 使用多个请求代理，并在最后回退到直连

```yaml
request:
  proxy:
    default_pool: main
    servers:
      - id: exit-a
        url: http://10.0.0.1:7890
        proxy_protocol: v2
      - id: exit-b
        url: socks5://10.0.0.2:1080
    pools:
      - id: main
        direct_fallback: true
        servers:
          - ref: exit-a
          - ref: exit-b
```

依次尝试 `exit-a`、`exit-b`、直连。

### 按客户端分配到多个代理

```yaml
request:
  proxy:
    default_pool: main
    servers:
      - id: exit-a
        url: http://10.0.0.1:7890
      - id: exit-b
        url: http://10.0.0.2:7890
    pools:
      - id: main
        strategy: ip_hash
        servers:
          - ref: exit-a
            weight: 2000
          - ref: exit-b
            weight: 1000
```

约三分之二的客户端固定使用 `exit-a`，其余使用 `exit-b`。

### 不同站点使用不同代理池

```yaml
request:
  proxy:
    default_pool: main
    servers:
      - id: exit-a
        url: http://10.0.0.1:7890
      - id: exit-b
        url: http://10.0.0.2:7890
    pools:
      - id: main
        servers:
          - ref: exit-a
      - id: secondary
        servers:
          - ref: exit-b

sites:
  - host: gh.example.com
    mode: github                   # 沿用 default_pool 指定的 main

  - host: docker.example.com
    mode: container_registry_single
    self_url: https://docker.example.com
    request_proxy_pool: secondary  # 此站点使用 secondary

  - host: pypi.example.com
    mode: pypi
    request_proxy_pool: direct     # 此站点直连
```

### 配置 IP 池（随机策略）

```yaml
request:
  ip_pool:
    enabled: true
    default_strategy: random
    subnets:
      - '2001:db8::/48'
```

### 配置 IP 池（不同站点不同策略）

```yaml
request:
  ip_pool:
    enabled: true
    default_strategy: none     # 默认不使用 IP 池
    subnets:
      - '2001:db8::/48'

sites:
  - host: docker.example.com
    mode: container_registry_single
    self_url: https://docker.example.com
    ip_pool_strategy: ip_hash  # 此站点使用 ip_hash
```

### 向上游添加自定义请求头

```yaml
request:
  header:
    modify:
      X-Custom-Header: 'my-value'
      Authorization: 'Bearer secret-token'
```

### 自定义删除头部列表

```yaml
request:
  header:
    delete:
      - 'Via'
      - 'X-Forwarded-For'
      - 'X-Forwarded-Proto'
      - 'X-Forwarded-Host'
      - 'CDN-Loop'
      - 'CF-Connecting-IP'
      - 'CF-Connecting-IPv6'
      - 'CF-EW-Via'
      - 'CF-IPCountry'
      - 'CF-Pseudo-IPv4'
      - 'Cf-Ray'
      - 'CF-Visitor'
      - 'Cf-Warp-Tag-Id'
      - 'X-My-Internal-Header'  # 额外删除自定义头部
```
