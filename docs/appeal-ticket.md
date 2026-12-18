# 账单申诉工单（Appeal Ticket）

> 计费透明与可审计的闭环组件。基于 `recordId` 一键导出完整证据包（计费明细 + 规则快照 + 哈希链校验 + 审计轨迹），把「计费不透明 / 退款难 / 对账难」这些竞品软肋变成可交付能力。

## 1. 它解决什么

司机对某笔停车费有异议时，运营需要一份**当时计费的不可抵赖证据**来决策退款。难点在于：

- 计费规则后来改过 → 必须用「计费那一刻」的规则快照，不能用现在的；
- 账单可能被暗改 → 必须有哈希链校验，证明记录未被篡改；
- 证据要可交接 → 一份自包含、人类可读、可校验封签的导出物。

申诉工单在创建时**冻结**一份自包含证据包（Audit Package），并用 SHA-256 封签。此后规则变更、链条增长都不会改写这份证据；导出时重新计算封签，即可判断证据包是否被篡改。

## 2. 核心概念

### 2.1 工单状态机

```
PENDING ──→ IN_REVIEW ──→ RESOLVED（已解决，可退款）
   │             └──────→ REJECTED（已驳回）
   ├────────────→ RESOLVED
   └────────────→ REJECTED
```

| 状态 | 含义 | 可流转到 |
|---|---|---|
| `PENDING` | 待受理 | IN_REVIEW / RESOLVED / REJECTED |
| `IN_REVIEW` | 处理中 | RESOLVED / REJECTED |
| `RESOLVED` | 已解决（终态） | — |
| `REJECTED` | 已驳回（终态） | — |

- 终态不可再变更；结单（`RESOLVED`/`REJECTED`）必须填写处理结论 `resolution`。
- 状态流转在领域层强校验，非法流转返回 400。

### 2.2 冻结证据包（AppealPackage）

| 字段 | 说明 |
|---|---|
| `packageVersion` | 证据包格式版本，当前 `1.0` |
| `ticketNo` / `recordId` / `lotId` / `plateNumber` / `vehicleType` | 身份信息 |
| `entryTime` / `exitTime` | 起止时间（unix 秒） |
| `baseAmount` / `discountAmount` / `finalAmount` | 金额（分） |
| `details[]` | 逐步计费明细：每步命中原因、贡献、运行中基础/优惠累计 |
| `ruleSnapshots[]` | 计费当时的规则配置快照（含是否命中） |
| `inputJson` | 计费输入快照（时间、车型、是否节假日等） |
| `chain` | 创建时对该车场哈希链的校验结果（长度 / 是否有效 / 断裂位置） |
| `auditTrail[]` | 该账单引用的审计记录（序号 / 哈希 / 前序哈希 / 单条哈希有效性） |

**封签**：以上内容的规范化 JSON 做 SHA-256，得到 `packageHash`，存于工单且与包体分离。导出时重算比对，`sealValid=false` 即表示证据被篡改。

## 3. API 参考

所有金额单位为**分**。租户 ID 取自请求 `tenantId`，为空时回落到上下文（网关 JWT/中间件注入）。

| RPC | 方法 / 路径 | 用途 |
|---|---|---|
| `CreateAppealTicket` | `POST /api/v1/billing/appeals` | 基于 recordId 冻结证据包并开工单 |
| `GetAppealTicket` | `GET /api/v1/billing/appeals/{ticketNo}` | 查单个工单 |
| `ListAppealTickets` | `GET /api/v1/admin/billing/appeals` | 多维过滤分页列表 |
| `UpdateAppealTicketStatus` | `POST /api/v1/admin/billing/appeals/{ticketNo}/status` | 状态流转 / 结单 |
| `ExportAppealPackage` | `GET /api/v1/billing/appeals/{ticketNo}/package` | 一键导出证据包 + Markdown 报告 |

### 3.1 开工单

请求：
```json
{
  "recordId": "REC-1001",
  "reason": "出场收费与场内公示不符，申请核对",
  "plateNumber": "粤B12345"
}
```

响应（节选）：
```json
{
  "code": 0,
  "message": "success",
  "data": {
    "ticketNo": "AP-20261217-1F3A9C2D",
    "recordId": "REC-1001",
    "status": "PENDING",
    "plateNumber": "粤B12345",
    "packageHash": "3a7f...c91e",
    "createdAt": "2026-12-17T02:15:00Z"
  }
}
```

### 3.2 一键导出证据包

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "packageVersion": "1.0",
    "ticketNo": "AP-20261217-1F3A9C2D",
    "finalAmount": 1300,
    "details": [ { "step": 1, "kind": "final", "description": "应收", "amount": 1300 } ],
    "chain": { "total": 21, "valid": true },
    "auditTrail": [ { "sequence": 17, "hashValid": true } ]
  },
  "packageHash": "3a7f...c91e",
  "sealValid": true,
  "markdown": "# 账单申诉证据包\n..."
}
```

`markdown` 是可直接贴进退款审批单 / 工单系统的人类可读报告。

### 3.3 结单

```json
{ "status": "RESOLVED", "handler": "张三", "resolution": "核实后退还差额 5 元" }
```

## 4. curl 示例

```bash
TOKEN=<管理员JWT>
BASE=http://localhost:8000

# 1) 开工单（冻结证据包）
TICKET=$(curl -s -X POST "$BASE/api/v1/billing/appeals" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"recordId":"REC-1001","reason":"收费金额有误","plateNumber":"粤B12345"}' \
  | jq -r '.data.ticketNo')

# 2) 一键导出证据包并校验封签
curl -s "$BASE/api/v1/billing/appeals/$TICKET/package" \
  -H "Authorization: Bearer $TOKEN" | jq '{sealValid, chain: .data.chain, details: .data.details}'

# 3) 导出为人类可读 Markdown 报告（可直接存档）
curl -s "$BASE/api/v1/billing/appeals/$TICKET/package" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.markdown' > appeal-$TICKET.md

# 4) 结单
curl -s -X POST "$BASE/api/v1/admin/billing/appeals/$TICKET/status" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"status":"RESOLVED","handler":"张三","resolution":"核实后退还差额"}'

# 5) 工单列表（按状态过滤）
curl -s "$BASE/api/v1/admin/billing/appeals?status=RESOLVED&page=1&pageSize=20" \
  -H "Authorization: Bearer $TOKEN" | jq '{total, data}'
```

## 5. 如何打竞品软肋

| 竞品软肋（来自前文调研） | 本工单的应对 |
|---|---|
| 计费逻辑混乱、月卡失效、误识别乱扣费 | 每笔账单一键导出逐步明细，命中原因/每项贡献可解释 |
| 账单可被暗改、申诉无据 | SHA-256 哈希链校验 + 证据包封签，篡改可被检测 |
| 退款难、客服踢皮球 | 自包含证据包 + Markdown 报告，退款决策有据可依、可交接 |
| 改规则后历史账单无法复现 | 规则快照 + 输入快照随证据包冻结 |

## 6. 实现要点

- **证据不可变**：`package_json` / `package_hash` 字段设为 Ent `Immutable`，`Update` 只改状态/处理人/结论/时间。
- **租户隔离**：新表纳入 `TenantScopes` / `TenantTypes`，工单号 `(tenant_id, ticket_no)` 唯一索引；跨租户查询/更新互相不可见。
- **优雅降级**：未装配 AppealUseCase 时，5 个接口返回 503 `申诉工单功能未启用`，不影响计费主流程。
- **无计费路径侵入**：工单只读现有审计仓储，不改变 `CalculateFee` 的任何金额语义。

## 7. 变更清单

| 文件 | 变更 |
|---|---|
| `internal/billing/biz/appeal.go` | 新增：工单实体、状态机、证据包构建/封签、导出校验、Markdown 渲染、用例 |
| `internal/billing/data/ent/schema/billingappealticket.go` | 新增：工单表 schema（租户隔离、唯一工单号、状态索引） |
| `internal/billing/data/ent/*` | 重新生成：Ent 代码与迁移 |
| `internal/billing/data/appeal.go` | 新增：工单仓储实现 |
| `internal/billing/data/tenant_scope.go` / `data.go` | 注册租户隔离与仓储 provider |
| `api/billing/v1/billing.proto` | 新增：5 个 RPC 与消息定义 |
| `api/billing/v1/billing*.pb.go` | 重新生成：proto 代码 |
| `internal/billing/service/appeal.go` / `appeal_convert.go` | 新增：RPC handlers 与领域→proto 转换 |
| `internal/billing/service/billing.go` | 修改：`WithAppeal` option 装配 |
| `cmd/billing/main.go` | 装配：工单仓储、AppealUseCase |
| `internal/billing/biz/appeal_test.go` / `data/appeal_test.go` | 新增：领域 + 仓储集成测试 |

## 8. 验证

```bash
export GOTOOLCHAIN=auto GOSUMDB=sum.golang.org
go test ./...                                  # 全项目测试通过
go vet ./internal/billing/... ./cmd/billing/...
go build ./...
```

测试覆盖：状态机合法/非法流转、证据包冻结内容、封签校验与篡改检测、结单守卫、Markdown 渲染、仓储 CRUD/唯一工单号/多维过滤/跨租户隔离/证据字段不可变。
