package biz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/uuid"

	"github.com/xuanyiying/smart-park/pkg/tenant"
)

// ---- fake appeal repo ------------------------------------------------------

type fakeAppealRepo struct {
	tickets   map[string]*AppealTicket
	updateErr error
}

func newFakeAppealRepo() *fakeAppealRepo {
	return &fakeAppealRepo{tickets: make(map[string]*AppealTicket)}
}

func (f *fakeAppealRepo) Create(ctx context.Context, t *AppealTicket) error {
	f.tickets[t.TicketNo] = t
	return nil
}

func (f *fakeAppealRepo) GetByTicketNo(ctx context.Context, tenantID uuid.UUID, ticketNo string) (*AppealTicket, error) {
	return f.tickets[ticketNo], nil
}

func (f *fakeAppealRepo) List(ctx context.Context, q AppealQuery) ([]*AppealTicket, int64, error) {
	out := make([]*AppealTicket, 0, len(f.tickets))
	for _, t := range f.tickets {
		if q.Status != "" && t.Status != q.Status {
			continue
		}
		if q.RecordID != "" && t.RecordID != q.RecordID {
			continue
		}
		out = append(out, t)
	}
	return out, int64(len(out)), nil
}

func (f *fakeAppealRepo) Update(ctx context.Context, t *AppealTicket) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	f.tickets[t.TicketNo] = t
	return nil
}

// helper: build a valid audit log with a matching stored hash.
func appealTestAudit(t *testing.T, tenantID, lotID uuid.UUID, recordID, plate string, seq int64, prev, hash string) *AuditLog {
	t.Helper()
	a := &AuditLog{
		ID: uuid.New(), TenantID: tenantID, LotID: lotID,
		RecordID: recordID, PlateNumber: plate, VehicleType: "small",
		EntryTime: time.Unix(1700000000, 0), ExitTime: time.Unix(1700007200, 0),
		BaseAmount: 1500, DiscountAmount: 200, FinalAmount: 1300,
		DetailsJSON:      `[{"step":1,"kind":"final","description":"应收","amount":1300,"running_base":1500,"running_disc":200}]`,
		RuleSnapshotJSON: `[{"rule_id":"r1","rule_name":"默认","matched":true}]`,
		InputJSON:        `{"record_id":"` + recordID + `","lot_id":"` + lotID.String() + `","plate_number":"` + plate + `","vehicle_type":"small","entry_time":1700000000,"exit_time":1700007200,"duration_sec":7200}`,
		Sequence:         seq, PrevHash: prev, Hash: hash, CreatedAt: time.Unix(1700007200, 0),
	}
	// Make the stored hash authentic so HashValid is true in the package.
	if hash == "" {
		h, err := ComputeAuditHash(a)
		if err != nil {
			t.Fatal(err)
		}
		a.Hash = h
	}
	return a
}

func TestAppealStatusTransitions(t *testing.T) {
	cases := []struct {
		from, to string
		want     bool
	}{
		{AppealStatusPending, AppealStatusInReview, true},
		{AppealStatusPending, AppealStatusResolved, true},
		{AppealStatusPending, AppealStatusRejected, true},
		{AppealStatusInReview, AppealStatusResolved, true},
		{AppealStatusInReview, AppealStatusRejected, true},
		{AppealStatusResolved, AppealStatusInReview, false}, // terminal
		{AppealStatusRejected, AppealStatusPending, false},  // terminal
		{AppealStatusPending, "BOGUS", false},
	}
	for _, c := range cases {
		if got := CanTransitionAppeal(c.from, c.to); got != c.want {
			t.Errorf("CanTransition(%s->%s)=%v want %v", c.from, c.to, got, c.want)
		}
	}
	if !IsValidAppealStatus(AppealStatusInReview) || IsValidAppealStatus("X") {
		t.Error("IsValidAppealStatus misbehaved")
	}
}

func TestCreateTicketFreezesPackageWithSeal(t *testing.T) {
	tenantID := uuid.New()
	lotID := uuid.New()
	recordID := "REC-APPEAL-1"
	a1 := appealTestAudit(t, tenantID, lotID, recordID, "粤B12345", 1, GenesisHash, "")
	ar := &fakeAuditRepo{records: []*AuditLog{a1}}
	repo := newFakeAppealRepo()
	uc := NewAppealUseCase(ar, repo, log.NewStdLogger(nil))

	ctx := tenant.WithTenant(context.Background(), &tenant.TenantInfo{ID: tenantID})
	ticket, err := uc.CreateTicket(ctx, tenantID, recordID, "收费金额有误", "")
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if ticket.Status != AppealStatusPending {
		t.Fatalf("status=%s want PENDING", ticket.Status)
	}
	if ticket.PlateNumber != "粤B12345" {
		t.Fatalf("plate=%s", ticket.PlateNumber)
	}
	if !strings.HasPrefix(ticket.TicketNo, "AP-") {
		t.Fatalf("ticket no=%s", ticket.TicketNo)
	}

	// Export and verify the seal and frozen content.
	_, pkg, valid, err := uc.ExportPackage(ctx, tenantID, ticket.TicketNo)
	if err != nil {
		t.Fatalf("ExportPackage: %v", err)
	}
	if !valid {
		t.Fatal("seal invalid on a freshly created ticket")
	}
	if pkg.RecordID != recordID || pkg.FinalAmount != 1300 {
		t.Fatalf("package content mismatch: %+v", pkg)
	}
	if len(pkg.Details) != 1 || len(pkg.RuleSnapshots) != 1 {
		t.Fatalf("package snapshots missing: details=%d snaps=%d", len(pkg.Details), len(pkg.RuleSnapshots))
	}
	if pkg.Chain == nil || !pkg.Chain.Valid {
		t.Fatalf("chain verification missing/invalid: %+v", pkg.Chain)
	}
	if len(pkg.AuditTrail) != 1 || !pkg.AuditTrail[0].HashValid {
		t.Fatalf("audit trail invalid: %+v", pkg.AuditTrail)
	}
}

func TestExportPackageDetectsTamper(t *testing.T) {
	tenantID := uuid.New()
	lotID := uuid.New()
	recordID := "REC-APPEAL-2"
	a1 := appealTestAudit(t, tenantID, lotID, recordID, "粤B99999", 1, GenesisHash, "")
	repo := newFakeAppealRepo()
	uc := NewAppealUseCase(&fakeAuditRepo{records: []*AuditLog{a1}}, repo, log.NewStdLogger(nil))
	ctx := tenant.WithTenant(context.Background(), &tenant.TenantInfo{ID: tenantID})

	ticket, err := uc.CreateTicket(ctx, tenantID, recordID, "重复收费", "")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate offline tampering of the frozen JSON while keeping the old seal.
	ticket.PackageJSON = strings.Replace(ticket.PackageJSON, `"final_amount":1300`, `"final_amount":1`, 1)
	repo.tickets[ticket.TicketNo] = ticket

	_, _, valid, err := uc.ExportPackage(ctx, tenantID, ticket.TicketNo)
	if err != nil {
		t.Fatal(err)
	}
	if valid {
		t.Fatal("tampered package must fail seal verification")
	}
}

func TestUpdateStatusAndGuards(t *testing.T) {
	tenantID := uuid.New()
	lotID := uuid.New()
	recordID := "REC-APPEAL-3"
	a1 := appealTestAudit(t, tenantID, lotID, recordID, "粤B00001", 1, GenesisHash, "")
	repo := newFakeAppealRepo()
	uc := NewAppealUseCase(&fakeAuditRepo{records: []*AuditLog{a1}}, repo, log.NewStdLogger(nil))
	ctx := tenant.WithTenant(context.Background(), &tenant.TenantInfo{ID: tenantID})

	ticket, err := uc.CreateTicket(ctx, tenantID, recordID, "测试", "")
	if err != nil {
		t.Fatal(err)
	}
	// Closing without a resolution must fail.
	if _, err := uc.UpdateStatus(ctx, tenantID, ticket.TicketNo, AppealStatusResolved, "张三", ""); err == nil {
		t.Fatal("closing without resolution should fail")
	}
	// Valid transition.
	closed, err := uc.UpdateStatus(ctx, tenantID, ticket.TicketNo, AppealStatusResolved, "张三", "核实后退还差额")
	if err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	if closed.Status != AppealStatusResolved || closed.Handler != "张三" || closed.ResolvedAt == nil {
		t.Fatalf("closed ticket mismatch: %+v", closed)
	}
	// Terminal ticket cannot transition again.
	if _, err := uc.UpdateStatus(ctx, tenantID, ticket.TicketNo, AppealStatusInReview, "", "x"); err == nil {
		t.Fatal("terminal ticket should be immutable")
	}
}

func TestCreateTicketValidationAndMissing(t *testing.T) {
	tenantID := uuid.New()
	uc := NewAppealUseCase(&fakeAuditRepo{}, newFakeAppealRepo(), log.NewStdLogger(nil))
	ctx := tenant.WithTenant(context.Background(), &tenant.TenantInfo{ID: tenantID})
	// Missing tenant must fail closed (no cross-tenant read/write with uuid.Nil).
	if _, err := uc.CreateTicket(context.Background(), uuid.Nil, "REC-X", "理由", ""); err == nil {
		t.Fatal("nil tenant should fail closed")
	}
	if _, _, _, err := uc.ExportPackage(context.Background(), uuid.Nil, "AP-X"); err == nil {
		t.Fatal("ExportPackage with nil tenant should fail closed")
	}
	if _, err := uc.CreateTicket(ctx, tenantID, "", "理由", ""); err == nil {
		t.Fatal("empty recordID should fail")
	}
	if _, err := uc.CreateTicket(ctx, tenantID, "REC-X", "", ""); err == nil {
		t.Fatal("empty reason should fail")
	}
	if _, err := uc.CreateTicket(ctx, tenantID, "REC-X", "理由", ""); err == nil {
		t.Fatal("missing audit record should fail")
	}
}

func TestRenderAppealPackageMarkdown(t *testing.T) {
	tenantID := uuid.New()
	lotID := uuid.New()
	recordID := "REC-MD-1"
	a1 := appealTestAudit(t, tenantID, lotID, recordID, "粤B12345", 1, GenesisHash, "")
	repo := newFakeAppealRepo()
	uc := NewAppealUseCase(&fakeAuditRepo{records: []*AuditLog{a1}}, repo, log.NewStdLogger(nil))
	ctx := tenant.WithTenant(context.Background(), &tenant.TenantInfo{ID: tenantID})
	ticket, err := uc.CreateTicket(ctx, tenantID, recordID, "测试渲染", "")
	if err != nil {
		t.Fatal(err)
	}
	tkt, pkg, valid, err := uc.ExportPackage(ctx, tenantID, ticket.TicketNo)
	if err != nil {
		t.Fatal(err)
	}
	md := RenderAppealPackageMarkdown(tkt, pkg, valid)
	for _, want := range []string{"账单申诉证据包", ticket.TicketNo, "计费明细", "哈希链校验", "有效（未被篡改）"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q", want)
		}
	}
	// Verify it is also valid JSON-serializable package for API transport.
	if _, err := json.Marshal(pkg); err != nil {
		t.Fatalf("package not serializable: %v", err)
	}
}
