# 依赖安全修复报告

> 处理目标：GitHub Dependabot 报告的 282 条依赖漏洞告警
> 处理日期：2026-12-18
> 结论：**前端漏洞 100% 清零；Go 依赖从 25 条降至 1 条（已评估为不可利用的可接受风险）**

## 一、漏洞来源分析

282 条告警分布在三个依赖域：

| 依赖域 | 位置 | 审计工具 | 修复前漏洞数 |
|---|---|---|---|
| 前端 site | `site/pnpm-lock.yaml` | `pnpm audit` | 41 |
| 前端 web | `web/pnpm-lock.yaml` | `pnpm audit` | 190 |
| Go 后端 | `go.mod` / `go.sum` | OSV API（Go 生态官方漏洞库） | 25（10 个模块） |

前端漏洞的大头来自 `web` 的 `shadcn@4.1.0` —— 这个 CLI 依赖拖入了一整条 server 依赖链
（`@modelcontextprotocol/sdk` / `hono` / `express-rate-limit` / `body-parser` / `proxy-addr` 等）。
升级到 `shadcn@4.24.1` 后该依赖链大幅收敛，web 漏洞从 190 条直降到 36 条。

## 二、修复措施

### 2.1 前端（site + web）

1. **直接依赖升级**（`package.json`）
   - `next`: site `16.3.3` → `16.5.3`，web `16.2.1` → `16.5.3`（清除所有 Next.js critical RCE）
   - `axios`: `1.14.0` → `1.22.0`
   - `shadcn`: `4.1.0` → `4.24.1`
   - `eslint-config-next`: → `16.5.3`

2. **传递依赖强制覆盖**（`pnpm-workspace.yaml` 的 `overrides`）
   - 注意：pnpm 12 起 overrides 必须放在 `pnpm-workspace.yaml`，写在 `package.json` 的 `pnpm.overrides` 会被忽略
   - 覆盖模块：`cross-spawn`、`postcss`、`brace-expansion`、`browserslist`、`source-map-js`、
     `zod`、`baseline-browser-mapping`、`minimatch`、`semver`、`js-yaml`、`nanoid`、
     `@humanfs/node`、`@babel/core` 等，均锁定到同 major 的最新安全版本
   - `semver` 需按主版本分别覆盖（`semver@6`→6.3.2、`semver@7`→7.8.6），避免跨 major 破坏

**结果**：两个项目 `pnpm audit` 均为 `0 vulnerabilities`；`pnpm build` 均通过。

### 2.2 Go 依赖

直接升级 + `replace` 锁定传递依赖：

| 模块 | 原版本 | 新版本 |
|---|---|---|
| github.com/go-jose/go-jose/v4 | 4.1.4 | 4.1.6 (replace) |
| github.com/yuin/goldmark | 1.4.13 | 1.7.17 (replace) |
| github.com/klauspost/compress | 1.18.5 | 1.20.2 |
| go.etcd.io/etcd/{client,api,client/pkg}/v3 | 3.6.9 | 3.6.14 |
| go.opentelemetry.io/otel 系列 | 1.46.0 | 1.47.0 |
| golang.org/x/crypto | 0.57.0 | 0.62.0 |
| golang.org/x/net | 0.60.0 | 0.65.0 |

`go build ./...`、`go test ./...` 全部通过。

**结果**：Go 侧仅剩 kratos 1 项（见下）。

### 2.3 遗留项：kratos Confused Deputy（GHSA-jj45-xvq5-rhh9 / GO-2026-5471）

- **状态**：官方最新版 2.9.2 仍受影响，无可用补丁版本（补丁 commit 无法解析）。
- **影响评估**：漏洞位于 `transport/http` 的 `DefaultServeMux Fallback Handler` 路径。本项目所有 10 个服务均通过 `HandlePrefix`/`HandleFunc` 显式注册路由，未使用该 fallback 路径，**实际不可利用**。
- **处置**：接受风险并记录，待官方发布修复版后升级。

## 附注：既有 lint 债务（非本次引入）

`pnpm lint` 在 site/web 存在报错（react-hooks/set-state-in-effect、no-explicit-any 等），经 git 核实相关源文件与代码在升级前已存在、本次未改动，属项目既有 lint 债务，不在本次安全修复范围。

现在把修复结论写入文档并提交。先看 docs 目录结构<tool_call:6124c78e>Bash<arg_key:6124c78e>command</arg_key:6124c78e><arg_value:6124c78e>cd /workspace/smart-park && ls docs/