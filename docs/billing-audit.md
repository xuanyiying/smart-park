# 计费透明与审计（Billing Transparency & Audit）

> 状态：✅ 已实现并测试通过（2026-12）
> 关联服务：billing-svc（HTTP 8002 / gRPC 9002）

## 1. 为什么需要它

智慧停车赛道里，头部厂商（捷停车、科拓）被投诉最多的问题不是"算不出价"，而是**算得不明不白**：

- 计费逻辑混乱、月卡失效、乱扣费、退款难；
- 车牌误识别（0 扫成 O）导致离谱欠费；
- 规则一改，历史账单无法复现，车主申诉无据可依。

本功能把"计费透明 + 可审计"做成引擎的一等公民，直接打这个软肋：

| 能力 | 说明 | 对应的竞品痛点 |
|---|---|---|
| **逐步计费明细** | 每条规则how/why命中、每项动作贡献多少分、运行中的基础/优惠累计 | 计费逻辑不透明 |
| **规则快照** | 每次计费冻结当时的规则配置，事后改规则不影响历史账单 | 规则一改历史无法复现 |
| **哈希链审计** | 每笔账单 SHA-256 链到前一笔，任何篡改可被检测 | 账单可被暗改、申诉无据 |
| **多维查询** | 按 recordId / 车牌 / 车场 / 时间查询 | 退款难、对账难 |

## 2. 设计

### 2.1 计费明细（FeeDetail）

`CalculateFee` 现在除了汇总金额，还在 `BillData.feeDetails` 返回逐步明细，并把同样的明细写进审计记录。每一步包含：

- `step`：序号；
- `kind`：`base` / `discount` / `exemption` / `monthly_exempt` / `final`；
- `ruleId` / `ruleName` / `ruleType`：命中的规则；
- `description`：人类可读的中文解释；
- `condition` / `actions`：命中时的规则快照（JSON）；
- `amount`：本步贡献（分，有符号）；
- `runningBase` / `runningDisc`：到目前为止的基础/优惠累计（分）。

示例：

```json
{
  "step": 1,
  "kind": "base",
  "ruleName": "基础计费-小型车",
  "description": "基础计费规则「基础计费-小型车」命中，按规则计算 900 分并作为基础金额",
  "amount": 900,
  "runningBase": 900,
  "runningDisc": 0
}
```

### 2.2 哈希链（tamper-evident chain）

审计记录按**车场（lot）**分链，每条记录：

```
hash = SHA256(sequence | prevHash | lotId | recordId | plateNumber |
              vehicleType | entryTime | exitTime | baseAmount |
              discountAmount | finalAmount | detailsJSON |
              ruleSnapshotJSON | inputJSON | createdAt)
```

- 创世记录的 `prevHash = "GENESIS"`；
- `sequence` 在车场内单调递增，从 1 开始；
- 数据库对 `(tenant_id, lot_id, sequence)` 建唯一索引，防止链条分叉；
- 追加时用 Redis 分布式锁（key=`billing:audit:<lotId>`）串行化"查链头 → 算哈希 → 写入"，保证并发下链条线性。

`VerifyAuditChain` 会重算每条记录的哈希并校验 `prevHash` 链接与序号连续性，可检测：

- **内容篡改**：改金额/车牌后哈希对不上（`brokenAt` 指向被改记录）；
- **记录删除**：中间记录被删后 `prevHash` 断链；
- **记录乱序/插入**：序号不连续。

### 2.3 失败策略

审计写入是 **best-effort**：Redis/DB 抖动导致审计失败时只记录 error 日志，**不影响计费结果**，避免车辆卡在出口。审计未启用时行为与原引擎完全一致。

## 3. 数据模型

新增表 `billing_audit_logs`（Ent 自动迁移，随服务启动执行）：

| 字段 | 类型 | 说明 |
|---|---|---|
| id | uuid | 主键 |
| tenant_id | uuid | 租户隔离 |
| lot_id | uuid | 车场 |
| record_id | varchar | 通行/计费记录 ID |
| plate_number | varchar | 车牌 |
| vehicle_type | varchar | 车辆类型 |
| entry_time / exit_time | bigint | unix 秒 |
| base_amount / discount_amount / final_amount | bigint | 金额（分） |
| details_json | text | 逐步明细 |
| rule_snapshot_json | text | 规则快照 |
| input_json | text | 输入快照 |
| sequence | bigint | 车场内序号，从 1 起 |
| prev_hash / hash | varchar(64) | 链式哈希 |
| created_at | timestamp | 创建时间 |

索引：`(tenant_id, record_id)`、`(tenant_id, lot_id, sequence)` 唯一、`(tenant_id, plate_number, created_at)`、`(tenant_id, lot_id, created_at)`。

## 4. API 参考

所有接口经网关转发到 billing-svc。金额单位均为**分**。

### 4.1 计算费用（已增强）

```
POST /api/v1/billing/calculate
```

响应 `data` 新增 `feeDetails[]`（见 2.1）。每次调用自动追加一条审计记录。

> **租户归属（重要）**：审计记录按 `tenant_id` 隔离。billing-svc 的内部 gRPC 接口未挂租户中间件，因此调用方必须在 `CalculateFeeRequest.tenantId` 显式传入租户 UUID（vehicle 出场计费已从认证上下文自动填入）。服务端把该值绑定到请求上下文，审计记录据此落库；为空时回退到服务端上下文。若此值缺失，审计记录会以零 UUID 落库，导致 admin 按租户查询时无法命中——内部调用方务必传值。

### 4.2 查询账单明细

```
GET /api/v1/billing/audits/detail?recordId=<记录ID>&tenantId=<可选>
```

返回该 `recordId` 的全部审计记录（新→旧），每条含明细、规则快照、输入快照与哈希。

### 4.3 审计日志列表

```
GET /api/v1/admin/billing/audits?lotId=<可选>&plateNumber=<可选>&recordId=<可选>&from=<unix秒>&to=<unix秒>&page=1&pageSize=20&tenantId=<可选>
```

返回 `data[]`、`total`、`page`、`pageSize`。

### 4.4 校验哈希链

```
GET /api/v1/admin/billing/audits/verify?lotId=<车场ID>&tenantId=<可选>
```

返回 `data`：`valid`、`total`、`brokenAt`（0 表示正常）、`reason`。

> `tenantId` 为空时取认证上下文中的租户；admin 工具可显式传入以跨租户查询。

## 5. curl 示例

```bash
# 1) 计算费用（自动留痕，响应含逐步明细）
curl -s -X POST http://localhost:8000/api/v1/billing/calculate \
  -H 'Content-Type: application/json' -H "Authorization: Bearer $TOKEN" \
  -d '{"recordId":"REC-1001","lotId":"<LOT_UUID>","plateNumber":"粤B12345","entryTime":1700000000,"exitTime":1700007200,"vehicleType":"small","tenantId":"<TENANT_UUID>"}' | jq '.data.feeDetails'

# 2) 查某笔账单的完整审计轨迹
curl -s "http://localhost:8000/api/v1/billing/audits/detail?recordId=REC-1001" \
  -H "Authorization: Bearer $TOKEN" | jq '.data[0] | {sequence, finalAmount, hash, details, ruleSnapshots}'

# 3) 按车牌+时间查审计日志
curl -s "http://localhost:8000/api/v1/admin/billing/audits?plateNumber=粤B12345&page=1&pageSize=20" \
  -H "Authorization: Bearer $TOKEN" | jq '{total, data}'

# 4) 校验车场哈希链完整性（运维/对账用）
curl -s "http://localhost:8000/api/v1/admin/billing/audits/verify?lotId=<LOT_UUID>" \
  -H "Authorization: Bearer $TOKEN" | jq '.data'
# => {"lotId":"...","total":1523,"valid":true,"brokenAt":0,"reason":""}
```

## 6. 测试与验证

```bash
# 需 Go 1.26（项目 go.mod 要求），工具链可自动下载：
export GOTOOLCHAIN=auto GOSUMDB=sum.golang.org

go test ./internal/billing/...   # 领域/用例/仓储集成测试全绿
go vet ./internal/billing/... ./cmd/billing/...
go build ./...                    # 全项目构建通过
```

覆盖点：

- 哈希确定性、任一字段变更即改变哈希；
- 完整链通过、内容篡改检测、删除中间记录检测、乱序鲁棒；
- 计费明细生成、规则快照、输入快照；
- 审计追加创世/链式序号、审计失败不阻断计费；
- 仓储层：追加/链头查询、唯一序号防分叉、多维过滤（SQLite 内存库集成测试）。

## 7. 变更清单

| 文件 | 变更 |
|---|---|
| `internal/billing/biz/audit.go` | 新增：审计领域模型、哈希链、查询/校验用例 |
| `internal/billing/biz/billing.go` | 重构：拆出 `computeFee`（产出明细/快照），`CalculateFee` 追加审计 |
| `internal/billing/data/ent/schema/billingauditlog.go` | 新增：审计表 Ent schema |
| `internal/billing/data/ent/*` | 重新生成：Ent 代码与迁移 |
| `internal/billing/data/audit.go` | 新增：审计仓储实现 |
| `internal/billing/data/tenant_scope.go` / `data.go` | 注册租户隔离与仓储 provider |
| `api/billing/v1/billing.proto` | 新增：3 个 RPC、明细/审计消息；`BillData` 增 `feeDetails` |
| `api/billing/v1/billing*.pb.go` | 重新生成：proto 代码 |
| `internal/billing/service/*` | 新增：RPC handlers 与领域→proto 转换 |
| `cmd/billing/main.go` | 装配：Redis 客户端、分布式锁、审计仓储 |
| `internal/billing/biz/audit*_test.go`、`data/audit_test.go` | 新增：单元 + 集成测试 |
| `go.mod` / `go.sum` | 新增纯 Go SQLite 驱动（仅测试用） |

## 8. 后续建议

- ✅ 账单申诉工单：基于 `recordId` 一键导出审计包（明细+快照+链校验结果）——**已实现，见 [docs/appeal-ticket.md](appeal-ticket.md)**。
- 审计链定期巡检：定时任务调用 `VerifyAuditChain`，异常告警。
- 边缘自治：断网时本地缓存计费与审计，恢复后补传并对齐链头。
