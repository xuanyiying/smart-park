package data

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/xuanyiying/smart-park/internal/billing/biz"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent/enttest"

	_ "modernc.org/sqlite"
)

func newTestAppealRepo(t *testing.T) (biz.AppealTicketRepo, func()) {
	t.Helper()
	sqldb, err := sql.Open("sqlite", "file:appeal_test?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	drv := entsql.OpenDB(dialect.SQLite, sqldb)
	client := enttest.NewClient(t, enttest.WithOptions(ent.Driver(drv)))
	return NewAppealTicketRepo(&Data{db: client}), func() { _ = client.Close(); _ = sqldb.Close() }
}

func sampleAppeal(ticketNo string, tenantID, lotID uuid.UUID, status string, created time.Time) *biz.AppealTicket {
	return &biz.AppealTicket{
		ID:          uuid.New(),
		TenantID:    tenantID,
		TicketNo:    ticketNo,
		LotID:       lotID,
		RecordID:    "REC-" + ticketNo,
		PlateNumber: "粤B12345",
		Status:      status,
		Reason:      "收费有误",
		PackageJSON: `{"final_amount":1300}`,
		PackageHash: strings.Repeat("a", 64),
		CreatedAt:   created,
		UpdatedAt:   created,
	}
}

func TestAppealRepoCreateAndGet(t *testing.T) {
	repo, cleanup := newTestAppealRepo(t)
	defer cleanup()

	ctx := context.Background()
	tenantID, lotID := uuid.New(), uuid.New()
	tkt := sampleAppeal("AP-20261217-AAAAAAAA", tenantID, lotID, biz.AppealStatusPending, time.Now())
	if err := repo.Create(ctx, tkt); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := repo.GetByTicketNo(ctx, tenantID, tkt.TicketNo)
	if err != nil {
		t.Fatalf("GetByTicketNo: %v", err)
	}
	if got == nil || got.Status != biz.AppealStatusPending || got.PackageHash != tkt.PackageHash {
		t.Fatalf("got mismatch: %+v", got)
	}

	// Wrong tenant must not see the ticket.
	other, err := repo.GetByTicketNo(ctx, uuid.New(), tkt.TicketNo)
	if err != nil {
		t.Fatalf("GetByTicketNo other tenant: %v", err)
	}
	if other != nil {
		t.Fatal("cross-tenant ticket leak")
	}
}

func TestAppealRepoUniqueTicketNo(t *testing.T) {
	repo, cleanup := newTestAppealRepo(t)
	defer cleanup()
	ctx := context.Background()
	tenantID, lotID := uuid.New(), uuid.New()
	no := "AP-20261217-BBBBBBBB"
	if err := repo.Create(ctx, sampleAppeal(no, tenantID, lotID, biz.AppealStatusPending, time.Now())); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if err := repo.Create(ctx, sampleAppeal(no, tenantID, lotID, biz.AppealStatusPending, time.Now())); err == nil {
		t.Fatal("duplicate ticket_no should fail via unique index")
	}
}

func TestAppealRepoListFilters(t *testing.T) {
	repo, cleanup := newTestAppealRepo(t)
	defer cleanup()
	ctx := context.Background()
	tenantID, lotID := uuid.New(), uuid.New()
	now := time.Now()
	_ = repo.Create(ctx, sampleAppeal("AP-1", tenantID, lotID, biz.AppealStatusPending, now))
	_ = repo.Create(ctx, sampleAppeal("AP-2", tenantID, lotID, biz.AppealStatusResolved, now.Add(time.Second)))
	_ = repo.Create(ctx, sampleAppeal("AP-3", tenantID, lotID, biz.AppealStatusResolved, now.Add(2*time.Second)))

	all, total, err := repo.List(ctx, biz.AppealQuery{TenantID: tenantID, Page: 1, PageSize: 10})
	if err != nil || total != 3 || len(all) != 3 {
		t.Fatalf("list all: total=%d len=%d err=%v", total, len(all), err)
	}
	resolved, total, err := repo.List(ctx, biz.AppealQuery{TenantID: tenantID, Status: biz.AppealStatusResolved, Page: 1, PageSize: 10})
	if err != nil || total != 2 || len(resolved) != 2 {
		t.Fatalf("list resolved: total=%d len=%d err=%v", total, len(resolved), err)
	}
	// Other tenant sees nothing.
	_, total, err = repo.List(ctx, biz.AppealQuery{TenantID: uuid.New(), Page: 1, PageSize: 10})
	if err != nil || total != 0 {
		t.Fatalf("list other tenant: total=%d err=%v", total, err)
	}
}

func TestAppealRepoUpdate(t *testing.T) {
	repo, cleanup := newTestAppealRepo(t)
	defer cleanup()
	ctx := context.Background()
	tenantID, lotID := uuid.New(), uuid.New()
	tkt := sampleAppeal("AP-20261217-CCCCCCCC", tenantID, lotID, biz.AppealStatusPending, time.Now())
	if err := repo.Create(ctx, tkt); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	tkt.Status = biz.AppealStatusResolved
	tkt.Handler = "李四"
	tkt.Resolution = "已退款"
	tkt.ResolvedAt = &now
	tkt.UpdatedAt = now
	if err := repo.Update(ctx, tkt); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, err := repo.GetByTicketNo(ctx, tenantID, tkt.TicketNo)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != biz.AppealStatusResolved || got.Handler != "李四" || got.Resolution != "已退款" || got.ResolvedAt == nil {
		t.Fatalf("update not persisted: %+v", got)
	}
	// Frozen evidence must be untouched by Update.
	if got.PackageHash != strings.Repeat("a", 64) {
		t.Fatalf("package hash changed on update: %s", got.PackageHash)
	}
}
