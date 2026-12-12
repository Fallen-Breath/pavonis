---
title: 认证、请求头与请求代理
order: 3
---

# 认证、请求头与请求代理

## 客户端认证

`container_registry_single`、`container_registry_any` 和 `any_url` 模式可以启用客户端认证，访问者需要提供用户名和密码（HTTP Basic Auth）。用户可以直接写在配置文件中，也可以放在外部用户文件里。用户文件支持定期热重载，更新用户列表无需重启 Pavonis。

站点配置的[静态文件](../config/sites#staticfileconfig-静态文件)不需要认证即可访问。

容器仓库模式下，访问需要认证的私有上游仓库时，客户端可以在凭据中附带上游仓库的凭据。

具体写法见 [ClientAuthConfig](../config/auth)。

## 请求头管理

Pavonis 向上游转发请求前，默认删除 `Via`、`X-Forwarded-For` 等反向代理头部和 Cloudflare 注入的头部，避免上游得知代理链信息。请求头和响应头也可以按需添加、修改或删除。

默认删除的头部列表和自定义写法见 [RequestConfig](../config/request#headermodificationconfig-请求头修改) 与 [ResponseConfig](../config/response)。

## 请求代理

上游请求可以经过一个或多个代理服务器，支持 `http`、`https`、`socks5`、`socks5h`，适合在网络访问受限的环境中部署。代理服务器可按需组织成多个代理池，池内代理可以按顺序使用、按权重随机分配，或让每个客户端固定使用其中一个。全局默认直连，可设置默认代理池并按站点单独覆盖。

某个代理连不上时自动换用池内其他代理，连续失败后会暂时屏蔽并在各池间共享该状态，也可以在池内所有代理都不可用时回退到直连。

```text
pool:  proxy1 ── 屏蔽中，跳过
       proxy2 ── 连不上，换一个
       proxy3 ── ✓ 经由 proxy3 访问上游

全部不可用 ──► 启用 direct_fallback ？ 直连上游 : 返回错误
```

配置方式见 [`RequestProxyConfig`](../config/request#requestproxyconfig-请求代理) 与站点的 [`request_proxy_pool`](../config/sites)。
