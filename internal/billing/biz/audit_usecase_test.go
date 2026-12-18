package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/uuid"

	v1 "github.com/xuanyiying/smart-park/api/billing/v1"
	"github.com/xuanyiying/smart-park/pkg/tenant"
)

// ---- fake audit repo -------------------------------------------------------

type fakeAuditRepo struct {
	records   []*AuditLog
	createErr error
}

func (f *fakeAuditRepo) Latest(ctx context.Context, tenantID, lotID uuid.UUID) (*AuditLog, error) {
	var latest *AuditLog
	for _, r := range f.records {
		if r.LotID == lotID && (tenantID == uuid.Nil || r.TenantID == tenantID) &&
			(latest == nil || r.Sequence > latest.Sequence) {
			latest = r
		}
	}
	return latest, nil
}

func (f *fakeAuditRepo) Create(ctx context.Context, log *AuditLog) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.records = append(f.records, log)
	return nil
}

func (f *fakeAuditRepo) GetByRecordID(ctx context.Context, tenantID uuid.UUID, recordID string) ([]*AuditLog, error) {
	var out []*AuditLog
	for _, r := range f.records {
		if r.RecordID == recordID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeAuditRepo) List(ctx context.Context, q AuditQuery) ([]*AuditLog, int64, error) {
	var out []*AuditLog
	for _, r := range f.records {
		if q.LotID != uuid.Nil && r.LotID != q.LotID {
			continue
		}
		if q.PlateNumber != "" && r.PlateNumber != q.PlateNumber {
			continue
		}
		if q.RecordID != "" && r.RecordID != q.RecordID {
			continue
		}
		out = append(out, r)
	}
	return out, int64(len(out)), nil
}

func (f *fakeAuditRepo) ListChain(ctx context.Context, tenantID, lotID uuid.UUID) ([]*AuditLog, error) {
	var out []*AuditLog
	for _, r := range f.records {
		if r.LotID == lotID {
			out = append(out, r)
		}
	}
	return out, nil
}

// ---- fake lock repo --------------------------------------------------------

type fakeLockRepo struct{}

func (f *fakeLockRepo) AcquireLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	return true, nil
}
func (f *fakeLockRepo) ReleaseLock(ctx context.Context, key, owner string) error { return nil }
func (f *fakeLockRepo) ExtendLock(ctx context.Context, key, owner string, ttl time.Duration) error {
	return nil
}
func (f *fakeLockRepo) GetLockOwner(ctx context.Context, key string) (string, error) { return "", nil }
func (f *fakeLockRepo) IsLocked(ctx context.Context, key string) (bool, error)       { return false, nil }
func (f *fakeLockRepo) TryLockWithRetry(ctx context.Context, key, owner string, ttl time.Duration, maxRetries int, interval time.Duration) (bool, error) {
	return true, nil
}

// ---- tests -----------------------------------------------------------------

func TestComputeFeeProducesFeeDetails(t *testing.T) {
	lotID := uuid.New()
	repo := newFakeBillingRuleRepo()
	repo.add(baseRule(lotID, 1))
	uc := newTestBillingUseCase(repo)

	entry := time.Date(2026, 10, 1, 10, 0, 0, 0, time.Local)
	req := feeRequest(lotID, entry, entry.Add(2*time.Hour), "small")

	comp, err := uc.computeFee(context.Background(), req)
	if err != nil {
		t.Fatalf("computeFee: %v", err)
	}
	if len(comp.Details) == 0 {
		t.Fatal("expected fee details to be produced")
	}
	// Must include a base step and a final step.
	kinds := map[string]bool{}
	for _, d := range comp.Details {
		kinds[d.Kind] = true
		if d.Step <= 0 {
			t.Errorf("detail step must be positive, got %d", d.Step)
		}
		if d.Description == "" {
			t.Error("detail description must not be empty (transparency requirement)")
		}
	}
	if !kinds["base"] {
		t.Error("expected a 'base' detail step")
	}
	if !kinds["final"] {
		t.Error("expected a 'final' detail step")
	}
	// The response itself must carry the same breakdown.
	if len(comp.Data.FeeDetails) != len(comp.Details) {
		t.Errorf("BillData.FeeDetails = %d, want %d", len(comp.Data.FeeDetails), len(comp.Details))
	}
	// Rule snapshot must record the evaluated rule with matched=true.
	if len(comp.RuleSnapshot) != 1 || !comp.RuleSnapshot[0].Matched {
		t.Errorf("expected one matched rule snapshot, got %+v", comp.RuleSnapshot)
	}
	// Input snapshot must be frozen.
	if comp.Input.RecordID != req.RecordId || comp.Input.PlateNumber != req.PlateNumber {
		t.Errorf("input snapshot mismatch: %+v", comp.Input)
	}
	if comp.Input.DurationSec != 7200 {
		t.Errorf("duration sec = %d, want 7200", comp.Input.DurationSec)
	}
}

func TestCalculateFee_AppendsAuditRecord(t *testing.T) {
	lotID := uuid.New()
	rules := newFakeBillingRuleRepo()
	rules.add(baseRule(lotID, 1))
	audits := &fakeAuditRepo{}
	uc := NewBillingUseCase(rules, log.NewStdLogger(io.Discard), nil,
		WithAudit(audits, &fakeLockRepo{}))

	tenantID := uuid.New()
	ctx := tenant.WithTenant(context.Background(), &tenant.TenantInfo{ID: tenantID})
	entry := time.Date(2026, 10, 1, 10, 0, 0, 0, time.Local)
	req := feeRequest(lotID, entry, entry.Add(2*time.Hour), "small")

	bill, err := uc.CalculateFee(ctx, req)
	if err != nil {
		t.Fatalf("CalculateFee: %v", err)
	}
	if len(audits.records) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(audits.records))
	}
	rec := audits.records[0]
	if rec.Sequence != 1 || rec.PrevHash != GenesisHash {
		t.Errorf("genesis record: seq=%d prev=%s", rec.Sequence, rec.PrevHash)
	}
	if rec.Hash == "" {
		t.Error("audit record must have a hash")
	}
	if rec.FinalAmount != bill.FinalAmount {
		t.Errorf("audit final=%d != bill final=%d", rec.FinalAmount, bill.FinalAmount)
	}
	if rec.RecordID != req.RecordId || rec.PlateNumber != req.PlateNumber {
		t.Errorf("audit identity mismatch: %+v", rec)
	}
	if rec.TenantID != tenantID {
		t.Errorf("audit tenant=%s, want %s", rec.TenantID, tenantID)
	}
}

func TestCalculateFee_AuditChainAcrossCalls(t *testing.T) {
	lotID := uuid.New()
	rules := newFakeBillingRuleRepo()
	rules.add(baseRule(lotID, 1))
	audits := &fakeAuditRepo{}
	uc := NewBillingUseCase(rules, log.NewStdLogger(io.Discard), nil,
		WithAudit(audits, &fakeLockRepo{}))

	entry := time.Date(2026, 10, 1, 10, 0, 0, 0, time.Local)
	for i := 0; i < 3; i++ {
		req := feeRequest(lotID, entry, entry.Add(time.Duration(i+1)*time.Hour), "small")
		if _, err := uc.CalculateFee(context.Background(), req); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if len(audits.records) != 3 {
		t.Fatalf("expected 3 records, got %d", len(audits.records))
	}
	res := VerifyAuditChain(lotID, audits.records)
	if !res.Valid {
		t.Fatalf("audit chain should be valid: %s", res.Reason)
	}
}

func TestCalculateFee_AuditFailureDoesNotBreakBilling(t *testing.T) {
	lotID := uuid.New()
	rules := newFakeBillingRuleRepo()
	rules.add(baseRule(lotID, 1))
	audits := &fakeAuditRepo{createErr: context.DeadlineExceeded}
	uc := NewBillingUseCase(rules, log.NewStdLogger(io.Discard), nil,
		WithAudit(audits, &fakeLockRepo{}))

	entry := time.Date(2026, 10, 1, 10, 0, 0, 0, time.Local)
	bill, err := uc.CalculateFee(context.Background(), feeRequest(lotID, entry, entry.Add(time.Hour), "small"))
	if err != nil {
		t.Fatalf("audit failure must not fail billing: %v", err)
	}
	if bill.FinalAmount <= 0 {
		t.Errorf("bill still must be computed, got %d", bill.FinalAmount)
	}
}

func TestGetBillDetailAndVerify(t *testing.T) {
	lotID := uuid.New()
	tenantID := uuid.New()
	rules := newFakeBillingRuleRepo()
	rules.add(baseRule(lotID, 1))
	audits := &fakeAuditRepo{}
	uc := NewBillingUseCase(rules, log.NewStdLogger(io.Discard), nil,
		WithAudit(audits, &fakeLockRepo{}))

	ctx := tenant.WithTenant(context.Background(), &tenant.TenantInfo{ID: tenantID})
	entry := time.Date(2026, 10, 1, 10, 0, 0, 0, time.Local)
	req := feeRequest(lotID, entry, entry.Add(2*time.Hour), "small")

	if _, err := uc.CalculateFee(ctx, req); err != nil {
		t.Fatalf("CalculateFee: %v", err)
	}

	details, err := uc.GetBillDetail(ctx, tenantID, req.RecordId)
	if err != nil {
		t.Fatalf("GetBillDetail: %v", err)
	}
	if len(details) != 1 {
		t.Fatalf("expected 1 detail record, got %d", len(details))
	}

	verify, err := uc.VerifyAuditChain(ctx, tenantID, lotID)
	if err != nil {
		t.Fatalf("VerifyAuditChain: %v", err)
	}
	if !verify.Valid {
		t.Errorf("chain should be valid: %s", verify.Reason)
	}
}

func TestQueryMethodsRejectWhenAuditDisabled(t *testing.T) {
	uc := newTestBillingUseCase(newFakeBillingRuleRepo())
	if _, err := uc.GetBillDetail(context.Background(), uuid.New(), "R"); err == nil {
		t.Error("GetBillDetail should error when auditing is disabled")
	}
	if _, _, err := uc.ListAuditLogs(context.Background(), AuditQuery{}); err == nil {
		t.Error("ListAuditLogs should error when auditing is disabled")
	}
	if _, err := uc.VerifyAuditChain(context.Background(), uuid.New(), uuid.New()); err == nil {
		t.Error("VerifyAuditChain should error when auditing is disabled")
	}
}

// keep v1 import used in case future tests need the request type directly.
var _ = v1.CalculateFeeRequest{}
