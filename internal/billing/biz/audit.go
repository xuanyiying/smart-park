// Package biz provides business logic for the billing service.
//
// This file implements billing transparency and auditability: every fee
// calculation produces a human-readable, step-by-step breakdown and an
// append-only audit record chained with SHA-256 so that tampering with any
// historical bill can be detected.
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

	"github.com/google/uuid"

	v1 "github.com/xuanyiying/smart-park/api/billing/v1"
	"github.com/xuanyiying/smart-park/pkg/lock"
	"github.com/xuanyiying/smart-park/pkg/tenant"
)

// GenesisHash is the previous-hash value used by the first record in a lot's
// audit chain. Using a fixed constant (rather than an empty string) makes the
// genesis record explicitly verifiable.
const GenesisHash = "GENESIS"

// auditLockTTL bounds how long the per-lot audit lock is held. It only needs to
// cover one "read latest -> hash -> insert" critical section.
const auditLockTTL = 10 * time.Second

// FeeDetail is one human-readable step in a fee calculation. Details are what
// make a bill explainable: instead of a single opaque number, an operator (or a
// disputing driver) can see exactly which rule added or removed how much.
type FeeDetail struct {
	Step        int    `json:"step"`
	Kind        string `json:"kind"` // base | rule | discount | exemption | cap | monthly_exempt | final
	RuleID      string `json:"rule_id,omitempty"`
	RuleName    string `json:"rule_name,omitempty"`
	RuleType    string `json:"rule_type,omitempty"`
	Description string `json:"description"` // human-readable explanation (Chinese)
	Condition   string `json:"condition,omitempty"`
	Actions     string `json:"actions,omitempty"`
	Amount      int64  `json:"amount"`       // signed contribution in cents
	RunningBase int64  `json:"running_base"` // base amount so far, cents
	RunningDisc int64  `json:"running_disc"` // discount so far, cents
}

// RuleSnapshot captures the exact rule configuration used at calculation
// time. Persisting it means a later rule edit can never rewrite what a past
// bill was based on — the cornerstone of an auditable tariff.
type RuleSnapshot struct {
	RuleID     string `json:"rule_id"`
	RuleName   string `json:"rule_name"`
	RuleType   string `json:"rule_type"`
	Priority   int    `json:"priority"`
	Conditions string `json:"conditions"`
	Actions    string `json:"actions"`
	Matched    bool   `json:"matched"`
}

// CalcInputSnapshot freezes the raw inputs of a calculation.
type CalcInputSnapshot struct {
	RecordID    string `json:"record_id"`
	LotID       string `json:"lot_id"`
	PlateNumber string `json:"plate_number"`
	VehicleType string `json:"vehicle_type"`
	EntryTime   int64  `json:"entry_time"` // unix seconds
	ExitTime    int64  `json:"exit_time"`  // unix seconds
	DurationSec int64  `json:"duration_sec"`
	IsHoliday   bool   `json:"is_holiday"`
}

// feeComputation bundles the result of one calculation with everything needed
// to audit it. It is produced by a single pass so the numbers in the bill and
// the numbers in the audit trail cannot drift apart.
type feeComputation struct {
	Data         *v1.BillData
	Details      []FeeDetail
	RuleSnapshot []RuleSnapshot
	Input        CalcInputSnapshot
}

// AuditLog is the domain representation of one immutable audit record.
type AuditLog struct {
	ID             uuid.UUID
	TenantID       uuid.UUID
	LotID          uuid.UUID
	RecordID       string
	PlateNumber    string
	VehicleType    string
	EntryTime      time.Time
	ExitTime       time.Time
	BaseAmount     int64 // cents
	DiscountAmount int64 // cents
	FinalAmount    int64 // cents
	// DetailsJSON, RuleSnapshotJSON, InputJSON are stored as text so schema
	// changes to the inner structures never require a DB migration.
	DetailsJSON      string
	RuleSnapshotJSON string
	InputJSON        string
	Sequence         int64 // monotonic per lot, starts at 1
	PrevHash         string
	Hash             string
	CreatedAt        time.Time
}

// auditPayload is the canonical, order-stable projection of an audit record
// used for hashing. Adding a field here changes every subsequent hash — that
// is intentional and must be done together with a schema version bump.
type auditPayload struct {
	Sequence         int64  `json:"sequence"`
	PrevHash         string `json:"prev_hash"`
	LotID            string `json:"lot_id"`
	RecordID         string `json:"record_id"`
	PlateNumber      string `json:"plate_number"`
	VehicleType      string `json:"vehicle_type"`
	EntryTime        int64  `json:"entry_time"`
	ExitTime         int64  `json:"exit_time"`
	BaseAmount       int64  `json:"base_amount"`
	DiscountAmount   int64  `json:"discount_amount"`
	FinalAmount      int64  `json:"final_amount"`
	DetailsJSON      string `json:"details_json"`
	RuleSnapshotJSON string `json:"rule_snapshot_json"`
	InputJSON        string `json:"input_json"`
	CreatedAt        int64  `json:"created_at"`
}

// canonical returns the deterministic JSON bytes fed into SHA-256.
func (a *AuditLog) canonical() ([]byte, error) {
	p := auditPayload{
		Sequence:         a.Sequence,
		PrevHash:         a.PrevHash,
		LotID:            a.LotID.String(),
		RecordID:         a.RecordID,
		PlateNumber:      a.PlateNumber,
		VehicleType:      a.VehicleType,
		EntryTime:        a.EntryTime.Unix(),
		ExitTime:         a.ExitTime.Unix(),
		BaseAmount:       a.BaseAmount,
		DiscountAmount:   a.DiscountAmount,
		FinalAmount:      a.FinalAmount,
		DetailsJSON:      a.DetailsJSON,
		RuleSnapshotJSON: a.RuleSnapshotJSON,
		InputJSON:        a.InputJSON,
		CreatedAt:        a.CreatedAt.Unix(),
	}
	return json.Marshal(p)
}

// ComputeAuditHash returns the SHA-256 hex digest binding a record to its
// predecessor and its full content. Any change to a stored field (including
// the amount) will make recomputation disagree with the stored hash.
func ComputeAuditHash(a *AuditLog) (string, error) {
	b, err := a.canonical()
	if err != nil {
		return "", fmt.Errorf("marshal audit payload: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// ChainVerification is the result of verifying a lot's audit chain.
type ChainVerification struct {
	LotID    uuid.UUID `json:"lot_id"`
	Total    int       `json:"total"`
	Valid    bool      `json:"valid"`
	BrokenAt int       `json:"broken_at"` // 1-based record position; 0 when valid
	Reason   string    `json:"reason"`
}

// VerifyAuditChain checks both hash integrity (each record's stored hash
// matches its content) and chain continuity (prev_hash links and monotonic
// sequence). Records must be supplied in sequence order; the data layer does
// that via an ORDER BY.
func VerifyAuditChain(lotID uuid.UUID, logs []*AuditLog) *ChainVerification {
	result := &ChainVerification{LotID: lotID, Total: len(logs), Valid: true}
	if len(logs) == 0 {
		return result
	}

	sorted := make([]*AuditLog, len(logs))
	copy(sorted, logs)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Sequence < sorted[j].Sequence })

	prevHash := GenesisHash
	var prevSeq int64
	for i, rec := range sorted {
		pos := i + 1

		// Content integrity: recompute from stored fields.
		computed, err := ComputeAuditHash(rec)
		if err != nil {
			result.Valid, result.BrokenAt, result.Reason = false, pos, "无法计算记录哈希: "+err.Error()
			return result
		}
		if !strings.EqualFold(computed, rec.Hash) {
			result.Valid, result.BrokenAt, result.Reason = false, pos, "记录哈希与内容不符（疑似篡改）"
			return result
		}

		// Chain continuity: link to predecessor and monotonic sequence.
		if rec.PrevHash != prevHash {
			result.Valid, result.BrokenAt, result.Reason = false, pos, "前序哈希不连续（链条断裂或记录缺失）"
			return result
		}
		expectedSeq := prevSeq + 1
		if rec.Sequence != expectedSeq {
			result.Valid, result.BrokenAt, result.Reason = false, pos,
				fmt.Sprintf("序号不连续：期望 %d，实际 %d", expectedSeq, rec.Sequence)
			return result
		}

		prevHash = rec.Hash
		prevSeq = rec.Sequence
	}
	return result
}

// AuditQuery holds the filters for audit log listing.
type AuditQuery struct {
	TenantID    uuid.UUID
	LotID       uuid.UUID    // uuid.Nil = any lot
	PlateNumber string       // empty = any plate
	RecordID    string       // empty = any record
	From        time.Time    // zero = no lower bound
	To          time.Time    // zero = no upper bound
	Page        int
	PageSize    int
}

// AuditLogRepo persists audit records. The data layer implements it with Ent.
type AuditLogRepo interface {
	// Latest returns the most recent record for a tenant's lot (by sequence),
	// used to obtain prev_hash and the next sequence number. Both tenant and
	// lot are required so one tenant cannot inherit another's chain head.
	// nil, nil means no records.
	Latest(ctx context.Context, tenantID, lotID uuid.UUID) (*AuditLog, error)
	// Create inserts one append-only record. Implementations must reject
	// duplicate (lot_id, sequence) pairs to prevent chain forks.
	Create(ctx context.Context, log *AuditLog) error
	// GetByRecordID returns all records for a record id, newest first.
	GetByRecordID(ctx context.Context, tenantID uuid.UUID, recordID string) ([]*AuditLog, error)
	// List returns a filtered, paginated slice and the total match count.
	List(ctx context.Context, q AuditQuery) ([]*AuditLog, int64, error)
	// ListChain returns all records for a lot ordered by sequence ascending.
	ListChain(ctx context.Context, tenantID, lotID uuid.UUID) ([]*AuditLog, error)
}

// recordAudit appends an immutable audit record for a completed calculation.
// A per-lot distributed lock serializes the "read latest -> hash -> insert"
// section so concurrent calculations cannot fork the hash chain.
func (uc *BillingUseCase) recordAudit(ctx context.Context, comp *feeComputation) error {
	if uc.auditRepo == nil {
		return nil // auditing disabled
	}

	lotID := comp.inputLotID()
	tenantID := tenant.TenantIDFromCtx(ctx)
	owner := lock.GenerateUniqueOwner()
	lockKey := lock.GenerateLockKey("billing:audit", lotID.String())

	acquired, err := uc.lockRepo.AcquireLock(ctx, lockKey, owner, auditLockTTL)
	if err != nil {
		return fmt.Errorf("acquire audit lock: %w", err)
	}
	if !acquired {
		return fmt.Errorf("audit lock busy for lot %s", lotID)
	}
	defer func() {
		if rerr := uc.lockRepo.ReleaseLock(ctx, lockKey, owner); rerr != nil {
			uc.log.WithContext(ctx).Warnf("release audit lock failed: %v", rerr)
		}
	}()

	latest, err := uc.auditRepo.Latest(ctx, tenantID, lotID)
	if err != nil {
		return fmt.Errorf("load latest audit: %w", err)
	}

	seq := int64(1)
	prevHash := GenesisHash
	if latest != nil {
		seq = latest.Sequence + 1
		prevHash = latest.Hash
	}

	detailsJSON, err := json.Marshal(comp.Details)
	if err != nil {
		return fmt.Errorf("marshal fee details: %w", err)
	}
	snapshotJSON, err := json.Marshal(comp.RuleSnapshot)
	if err != nil {
		return fmt.Errorf("marshal rule snapshot: %w", err)
	}
	inputJSON, err := json.Marshal(comp.Input)
	if err != nil {
		return fmt.Errorf("marshal input snapshot: %w", err)
	}

	rec := &AuditLog{
		ID:               uuid.New(),
		TenantID:         tenantID,
		LotID:            lotID,
		RecordID:         comp.Input.RecordID,
		PlateNumber:      comp.Input.PlateNumber,
		VehicleType:      comp.Input.VehicleType,
		EntryTime:        time.Unix(comp.Input.EntryTime, 0),
		ExitTime:         time.Unix(comp.Input.ExitTime, 0),
		BaseAmount:       comp.Data.BaseAmount,
		DiscountAmount:   comp.Data.DiscountAmount,
		FinalAmount:      comp.Data.FinalAmount,
		DetailsJSON:      string(detailsJSON),
		RuleSnapshotJSON: string(snapshotJSON),
		InputJSON:        string(inputJSON),
		Sequence:         seq,
		PrevHash:         prevHash,
		CreatedAt:        time.Now(),
	}

	hash, err := ComputeAuditHash(rec)
	if err != nil {
		return fmt.Errorf("compute audit hash: %w", err)
	}
	rec.Hash = hash

	if err := uc.auditRepo.Create(ctx, rec); err != nil {
		return fmt.Errorf("persist audit: %w", err)
	}
	return nil
}

// inputLotID parses the lot id from the frozen input snapshot.
func (c *feeComputation) inputLotID() uuid.UUID {
	id, _ := uuid.Parse(c.Input.LotID)
	return id
}

// GetBillDetail returns every audit record for a parking record id, newest
// first. Each record carries its own frozen fee breakdown and rule snapshot,
// which is what makes a past charge explainable even after rules change.
func (uc *BillingUseCase) GetBillDetail(ctx context.Context, tenantID uuid.UUID, recordID string) ([]*AuditLog, error) {
	if uc.auditRepo == nil {
		return nil, fmt.Errorf("审计功能未启用")
	}
	if strings.TrimSpace(recordID) == "" {
		return nil, fmt.Errorf("record_id 不能为空")
	}
	return uc.auditRepo.GetByRecordID(ctx, tenantID, recordID)
}

// ListAuditLogs returns a filtered, paginated view of the audit log.
func (uc *BillingUseCase) ListAuditLogs(ctx context.Context, q AuditQuery) ([]*AuditLog, int64, error) {
	if uc.auditRepo == nil {
		return nil, 0, fmt.Errorf("审计功能未启用")
	}
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize < 1 || q.PageSize > 100 {
		q.PageSize = 20
	}
	return uc.auditRepo.List(ctx, q)
}

// VerifyAuditChain verifies the tamper-evident hash chain for a lot.
func (uc *BillingUseCase) VerifyAuditChain(ctx context.Context, tenantID, lotID uuid.UUID) (*ChainVerification, error) {
	if uc.auditRepo == nil {
		return nil, fmt.Errorf("审计功能未启用")
	}
	if lotID == uuid.Nil {
		return nil, fmt.Errorf("lot_id 无效")
	}
	logs, err := uc.auditRepo.ListChain(ctx, tenantID, lotID)
	if err != nil {
		return nil, err
	}
	return VerifyAuditChain(lotID, logs), nil
}
