// Package biz provides business logic for the billing service.
//
// This file implements the billing dispute/appeal ticket. An appeal freezes a
// complete, self-contained audit package at creation time — fee breakdown,
// rule snapshot, input snapshot, hash-chain verification and the audit trail —
// so that a later rule edit or a growing chain can never rewrite the evidence
// behind a historical dispute. The package is sealed with a SHA-256 digest so
// tampering with an exported package can be detected.
package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/uuid"
)

// Appeal ticket lifecycle states.
const (
	AppealStatusPending  = "PENDING"   // 待受理
	AppealStatusInReview = "IN_REVIEW" // 处理中
	AppealStatusResolved = "RESOLVED"  // 已解决（支持退款）
	AppealStatusRejected = "REJECTED"  // 已驳回
)

// appealTransitions defines the allowed status transitions. Terminal states
// (RESOLVED / REJECTED) have no outgoing transitions. PENDING may go straight
// to a terminal state so operators can resolve simple cases in one step.
var appealTransitions = map[string][]string{
	AppealStatusPending:  {AppealStatusInReview, AppealStatusResolved, AppealStatusRejected},
	AppealStatusInReview: {AppealStatusResolved, AppealStatusRejected},
	AppealStatusResolved: {},
	AppealStatusRejected: {},
}

// IsValidAppealStatus reports whether s is a known appeal status.
func IsValidAppealStatus(s string) bool {
	_, ok := appealTransitions[s]
	return ok
}

// CanTransitionAppeal reports whether a ticket may move from -> to.
func CanTransitionAppeal(from, to string) bool {
	for _, allowed := range appealTransitions[from] {
		if allowed == to {
			return true
		}
	}
	return false
}

// AppealAuditRef is one entry of the audit trail embedded in an appeal
// package. hashValid is computed at package creation time so the package can
// state, at a glance, whether every referenced record was intact.
type AppealAuditRef struct {
	Sequence  int64  `json:"sequence"`
	Hash      string `json:"hash"`
	PrevHash  string `json:"prev_hash"`
	HashValid bool   `json:"hash_valid"`
}

// AppealPackage is the frozen evidence bundle for one disputed bill. It is
// serialized once at ticket creation and never regenerated, which is what
// keeps a dispute reproducible after rules change or the chain grows.
type AppealPackage struct {
	PackageVersion string             `json:"package_version"`
	TicketNo       string             `json:"ticket_no"`
	RecordID       string             `json:"record_id"`
	LotID          string             `json:"lot_id"`
	PlateNumber    string             `json:"plate_number"`
	VehicleType    string             `json:"vehicle_type"`
	GeneratedAt    string             `json:"generated_at"` // RFC3339
	EntryTime      int64              `json:"entry_time"`
	ExitTime       int64              `json:"exit_time"`
	BaseAmount     int64              `json:"base_amount"`
	DiscountAmount int64              `json:"discount_amount"`
	FinalAmount    int64              `json:"final_amount"`
	Details        []FeeDetail        `json:"details"`
	RuleSnapshots  []RuleSnapshot     `json:"rule_snapshots"`
	Input          *CalcInputSnapshot `json:"input"`
	Chain          *ChainVerification `json:"chain"`
	AuditTrail     []AppealAuditRef   `json:"audit_trail"`
}

const appealPackageVersion = "1.0"

// ComputeAppealPackageHash returns the SHA-256 digest of the canonical JSON
// projection of a package. The digest is computed over the package alone; the
// ticket stores it separately, so verifying is a simple recompute-and-compare.
func ComputeAppealPackageHash(p *AppealPackage) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("marshal appeal package: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// AppealTicket is the domain representation of a billing dispute ticket.
type AppealTicket struct {
	ID          uuid.UUID
	TenantID    uuid.UUID
	TicketNo    string
	RecordID    string
	LotID       uuid.UUID
	PlateNumber string
	Status      string
	Reason      string
	// PackageJSON is the frozen, canonical audit package. PackageHash seals it.
	PackageJSON string
	PackageHash string
	Handler     string
	Resolution  string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	ResolvedAt  *time.Time
}

// AppealQuery holds filters for ticket listing.
type AppealQuery struct {
	TenantID    uuid.UUID
	Status      string
	RecordID    string
	PlateNumber string
	From        time.Time
	To          time.Time
	Page        int
	PageSize    int
}

// AppealTicketRepo persists appeal tickets. Tenant scoping is enforced by the
// data layer's tenant hooks and repositories.
type AppealTicketRepo interface {
	Create(ctx context.Context, t *AppealTicket) error
	GetByTicketNo(ctx context.Context, tenantID uuid.UUID, ticketNo string) (*AppealTicket, error)
	List(ctx context.Context, q AppealQuery) ([]*AppealTicket, int64, error)
	// Update persists ticket state changes (status/handler/resolution/timestamps).
	// The frozen evidence (PackageJSON/PackageHash) is immutable and never updated.
	Update(ctx context.Context, t *AppealTicket) error
}

// AppealUseCase handles the dispute workflow. It depends on AuditLogRepo only
// to build the frozen evidence package at creation time.
type AppealUseCase struct {
	auditRepo  AuditLogRepo
	ticketRepo AppealTicketRepo
	log        *log.Helper
}

// NewAppealUseCase constructs an AppealUseCase. A nil ticketRepo disables the
// appeal feature (Get/Create return a clear error).
func NewAppealUseCase(auditRepo AuditLogRepo, ticketRepo AppealTicketRepo, logger log.Logger) *AppealUseCase {
	return &AppealUseCase{
		auditRepo:  auditRepo,
		ticketRepo: ticketRepo,
		log:        log.NewHelper(logger),
	}
}

// requireTenant rejects an empty tenant id. The billing service does not run a
// tenant middleware, so a request that carries neither an explicit tenantId nor
// a tenant in its context would otherwise reach repositories with uuid.Nil —
// and "no tenant filter" there means reading/writing across every tenant. For
// a write operation that freezes evidence, that is unacceptable. Fail closed.
func requireTenant(tenantID uuid.UUID) error {
	if tenantID == uuid.Nil {
		return fmt.Errorf("缺少租户标识：请提供 tenantId")
	}
	return nil
}

// newTicketNo builds a human-readable, collision-resistant ticket number:
// AP-YYYYMMDD-<8 hex chars>. The random suffix makes concurrent creates safe.
func newTicketNo(now time.Time) string {
	return fmt.Sprintf("AP-%s-%s", now.Format("20060102"), strings.ToUpper(uuid.New().String()[:8]))
}

// CreateTicket freezes an audit package for recordID and opens a ticket.
func (uc *AppealUseCase) CreateTicket(ctx context.Context, tenantID uuid.UUID, recordID, reason, plateHint string) (*AppealTicket, error) {
	if uc.ticketRepo == nil {
		return nil, fmt.Errorf("申诉工单功能未启用")
	}
	if err := requireTenant(tenantID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(recordID) == "" {
		return nil, fmt.Errorf("record_id 不能为空")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, fmt.Errorf("申诉理由不能为空")
	}
	if uc.auditRepo == nil {
		return nil, fmt.Errorf("审计功能未启用，无法生成证据包")
	}

	logs, err := uc.auditRepo.GetByRecordID(ctx, tenantID, recordID)
	if err != nil {
		return nil, fmt.Errorf("读取账单审计记录失败: %w", err)
	}
	if len(logs) == 0 {
		return nil, fmt.Errorf("未找到该账单的审计记录（record_id=%s）", recordID)
	}

	// Newest-first from the repo; the bill identity comes from the newest record.
	latest := logs[0]
	lotID := latest.LotID
	plate := latest.PlateNumber
	if plate == "" {
		plate = plateHint
	}

	// Full-chain verification for this lot at creation time.
	chainLogs, err := uc.auditRepo.ListChain(ctx, tenantID, lotID)
	if err != nil {
		return nil, fmt.Errorf("读取审计链失败: %w", err)
	}
	chain := VerifyAuditChain(lotID, chainLogs)

	now := time.Now()
	ticketNo := newTicketNo(now)
	pkg := buildAppealPackage(latest, logs, plate, chain)
	pkg.TicketNo = ticketNo
	// The audit trail is displayed newest-first; keep it that way for readers.
	sort.SliceStable(pkg.AuditTrail, func(i, j int) bool {
		return pkg.AuditTrail[i].Sequence > pkg.AuditTrail[j].Sequence
	})

	pkgHash, err := ComputeAppealPackageHash(pkg)
	if err != nil {
		return nil, err
	}
	pkgJSON, err := json.Marshal(pkg)
	if err != nil {
		return nil, fmt.Errorf("序列化证据包失败: %w", err)
	}

	ticket := &AppealTicket{
		ID:          uuid.New(),
		TenantID:    tenantID,
		TicketNo:    ticketNo,
		RecordID:    recordID,
		LotID:       lotID,
		PlateNumber: plate,
		Status:      AppealStatusPending,
		Reason:      strings.TrimSpace(reason),
		PackageJSON: string(pkgJSON),
		PackageHash: pkgHash,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := uc.ticketRepo.Create(ctx, ticket); err != nil {
		return nil, fmt.Errorf("创建申诉工单失败: %w", err)
	}
	return ticket, nil
}

// buildAppealPackage assembles the evidence bundle from frozen audit records.
func buildAppealPackage(latest *AuditLog, logs []*AuditLog, plate string, chain *ChainVerification) *AppealPackage {
	p := &AppealPackage{
		PackageVersion: appealPackageVersion,
		RecordID:       latest.RecordID,
		LotID:          latest.LotID.String(),
		PlateNumber:    plate,
		VehicleType:    latest.VehicleType,
		GeneratedAt:    time.Now().UTC().Format(time.RFC3339),
		EntryTime:      latest.EntryTime.Unix(),
		ExitTime:       latest.ExitTime.Unix(),
		BaseAmount:     latest.BaseAmount,
		DiscountAmount: latest.DiscountAmount,
		FinalAmount:    latest.FinalAmount,
		Chain:          chain,
	}

	_ = json.Unmarshal([]byte(latest.DetailsJSON), &p.Details)
	_ = json.Unmarshal([]byte(latest.RuleSnapshotJSON), &p.RuleSnapshots)
	var input CalcInputSnapshot
	if json.Unmarshal([]byte(latest.InputJSON), &input) == nil {
		p.Input = &input
	}

	for _, l := range logs {
		computed, err := ComputeAuditHash(l)
		p.AuditTrail = append(p.AuditTrail, AppealAuditRef{
			Sequence:  l.Sequence,
			Hash:      l.Hash,
			PrevHash:  l.PrevHash,
			HashValid: err == nil && strings.EqualFold(computed, l.Hash),
		})
	}
	return p
}

// GetTicket returns one ticket by its ticket number.
func (uc *AppealUseCase) GetTicket(ctx context.Context, tenantID uuid.UUID, ticketNo string) (*AppealTicket, error) {
	if uc.ticketRepo == nil {
		return nil, fmt.Errorf("申诉工单功能未启用")
	}
	if err := requireTenant(tenantID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(ticketNo) == "" {
		return nil, fmt.Errorf("ticket_no 不能为空")
	}
	return uc.ticketRepo.GetByTicketNo(ctx, tenantID, ticketNo)
}

// ListTickets returns a filtered, paginated ticket view.
func (uc *AppealUseCase) ListTickets(ctx context.Context, q AppealQuery) ([]*AppealTicket, int64, error) {
	if uc.ticketRepo == nil {
		return nil, 0, fmt.Errorf("申诉工单功能未启用")
	}
	if err := requireTenant(q.TenantID); err != nil {
		return nil, 0, err
	}
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize < 1 || q.PageSize > 100 {
		q.PageSize = 20
	}
	return uc.ticketRepo.List(ctx, q)
}

// UpdateStatus moves a ticket through its lifecycle. Terminal tickets are
// immutable. Resolution evidence (handler + conclusion) is required when
// closing a ticket.
func (uc *AppealUseCase) UpdateStatus(ctx context.Context, tenantID uuid.UUID, ticketNo, to, handler, resolution string) (*AppealTicket, error) {
	if uc.ticketRepo == nil {
		return nil, fmt.Errorf("申诉工单功能未启用")
	}
	if err := requireTenant(tenantID); err != nil {
		return nil, err
	}
	if !IsValidAppealStatus(to) {
		return nil, fmt.Errorf("无效的目标状态: %s", to)
	}
	t, err := uc.ticketRepo.GetByTicketNo(ctx, tenantID, ticketNo)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, fmt.Errorf("工单不存在（ticket_no=%s）", ticketNo)
	}
	if t.Status == to {
		return t, nil // idempotent
	}
	if !CanTransitionAppeal(t.Status, to) {
		return nil, fmt.Errorf("非法状态流转: %s -> %s", t.Status, to)
	}
	if (to == AppealStatusResolved || to == AppealStatusRejected) && strings.TrimSpace(resolution) == "" {
		return nil, fmt.Errorf("关闭工单必须填写处理结论")
	}

	now := time.Now()
	t.Status = to
	t.UpdatedAt = now
	if strings.TrimSpace(handler) != "" {
		t.Handler = strings.TrimSpace(handler)
	}
	if strings.TrimSpace(resolution) != "" {
		t.Resolution = strings.TrimSpace(resolution)
	}
	if to == AppealStatusResolved || to == AppealStatusRejected {
		t.ResolvedAt = &now
	}
	if err := uc.ticketRepo.Update(ctx, t); err != nil {
		return nil, fmt.Errorf("更新工单失败: %w", err)
	}
	return t, nil
}

// ExportPackage returns the frozen package together with a verification of its
// seal. valid=false means the stored JSON no longer matches PackageHash — i.e.
// the evidence was altered after the ticket was opened.
func (uc *AppealUseCase) ExportPackage(ctx context.Context, tenantID uuid.UUID, ticketNo string) (*AppealTicket, *AppealPackage, bool, error) {
	t, err := uc.GetTicket(ctx, tenantID, ticketNo)
	if err != nil {
		return nil, nil, false, err
	}
	var p AppealPackage
	if err := json.Unmarshal([]byte(t.PackageJSON), &p); err != nil {
		return nil, nil, false, fmt.Errorf("解析证据包失败: %w", err)
	}
	computed, err := ComputeAppealPackageHash(&p)
	if err != nil {
		return nil, nil, false, err
	}
	valid := strings.EqualFold(computed, t.PackageHash)
	return t, &p, valid, nil
}

// RenderAppealPackageMarkdown renders a human-readable dispute report. This is
// the "one-click export" artifact an operator can attach to a refund decision.
func RenderAppealPackageMarkdown(t *AppealTicket, p *AppealPackage, sealValid bool) string {
	var b strings.Builder
	b.WriteString("# 账单申诉证据包\n\n")
	fmt.Fprintf(&b, "- 工单号: %s\n", t.TicketNo)
	fmt.Fprintf(&b, "- 状态: %s\n", t.Status)
	fmt.Fprintf(&b, "- 申诉理由: %s\n", t.Reason)
	fmt.Fprintf(&b, "- 账单记录: %s\n", p.RecordID)
	fmt.Fprintf(&b, "- 车场: %s\n", p.LotID)
	fmt.Fprintf(&b, "- 车牌: %s\n", p.PlateNumber)
	fmt.Fprintf(&b, "- 生成时间: %s\n\n", p.GeneratedAt)

	b.WriteString("## 计费结果\n\n")
	b.WriteString("| 项目 | 金额(分) |\n|---|---:|\n")
	fmt.Fprintf(&b, "| 基础金额 | %d |\n", p.BaseAmount)
	fmt.Fprintf(&b, "| 优惠金额 | %d |\n", p.DiscountAmount)
	fmt.Fprintf(&b, "| 应收金额 | %d |\n\n", p.FinalAmount)

	b.WriteString("## 计费明细\n\n")
	b.WriteString("| 步骤 | 类型 | 规则 | 说明 | 贡献(分) | 基础累计 | 优惠累计 |\n")
	b.WriteString("|---:|---|---|---|---:|---:|---:|\n")
	for _, d := range p.Details {
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %d | %d | %d |\n",
			d.Step, d.Kind, d.RuleName, d.Description, d.Amount, d.RunningBase, d.RunningDisc)
	}
	b.WriteString("\n## 哈希链校验\n\n")
	if p.Chain != nil {
		fmt.Fprintf(&b, "- 链长度: %d\n- 校验结果: %t\n", p.Chain.Total, p.Chain.Valid)
		if !p.Chain.Valid {
			fmt.Fprintf(&b, "- 异常: 第 %d 条 — %s\n", p.Chain.BrokenAt, p.Chain.Reason)
		}
	}
	fmt.Fprintf(&b, "- 证据包封签: %s\n", map[bool]string{true: "有效（未被篡改）", false: "无效（内容已被篡改！）"}[sealValid])
	fmt.Fprintf(&b, "- 封签哈希: %s\n", t.PackageHash)
	return b.String()
}
