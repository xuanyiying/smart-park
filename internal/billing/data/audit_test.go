package data

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/xuanyiying/smart-park/internal/billing/biz"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent/enttest"

	// Pure-Go SQLite driver, registered under "sqlite".
	_ "modernc.org/sqlite"
)

func newTestAuditRepo(t *testing.T) (biz.AuditLogRepo, func()) {
	t.Helper()
	// ent.Open only whitelists its own driver names, so open database/sql
	// directly with modernc and wrap it in an ent SQLite driver.
	sqldb, err := sql.Open("sqlite", "file:audit_test?mode=memory&cache=shared&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	drv := entsql.OpenDB(dialect.SQLite, sqldb)
	client := enttest.NewClient(t, enttest.WithOptions(ent.Driver(drv)))
	return NewAuditLogRepo(&Data{db: client}), func() { _ = client.Close(); _ = sqldb.Close() }
}

func sampleAudit(seq int64, prev, hash string, lotID, tenantID uuid.UUID, plate, record string, created time.Time) *biz.AuditLog {
	return &biz.AuditLog{
		ID:               uuid.New(),
		TenantID:         tenantID,
		LotID:            lotID,
		RecordID:         record,
		PlateNumber:      plate,
		VehicleType:      "small",
		EntryTime:        time.Unix(1700000000, 0),
		ExitTime:         time.Unix(1700003600, 0),
		BaseAmount:       900,
		DiscountAmount:   0,
		FinalAmount:      900,
		DetailsJSON:      `[]`,
		RuleSnapshotJSON: `[]`,
		InputJSON:        `{}`,
		Sequence:         seq,
		PrevHash:         prev,
		Hash:             hash,
		CreatedAt:        created,
	}
}

func TestAuditRepo_AppendLatestAndChain(t *testing.T) {
	repo, cleanup := newTestAuditRepo(t)
	defer cleanup()
	ctx := context.Background()

	lotID, tenantID := uuid.New(), uuid.New()
	base := time.Now().UTC().Truncate(time.Second)

	r1 := sampleAudit(1, biz.GenesisHash, "hash1", lotID, tenantID, "粤B11111", "REC-1", base)
	r2 := sampleAudit(2, "hash1", "hash2", lotID, tenantID, "粤B22222", "REC-2", base.Add(time.Second))

	if err := repo.Create(ctx, r1); err != nil {
		t.Fatalf("create r1: %v", err)
	}
	if err := repo.Create(ctx, r2); err != nil {
		t.Fatalf("create r2: %v", err)
	}

	latest, err := repo.Latest(ctx, tenantID, lotID)
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if latest == nil || latest.Sequence != 2 || latest.Hash != "hash2" {
		t.Fatalf("expected latest seq=2 hash=hash2, got %+v", latest)
	}
	// A different tenant must not inherit this chain head.
	otherLatest, err := repo.Latest(ctx, uuid.New(), lotID)
	if err != nil {
		t.Fatalf("Latest(other tenant): %v", err)
	}
	if otherLatest != nil {
		t.Fatalf("expected nil chain head for other tenant, got %+v", otherLatest)
	}

	chain, err := repo.ListChain(ctx, tenantID, lotID)
	if err != nil {
		t.Fatalf("ListChain: %v", err)
	}
	if len(chain) != 2 || chain[0].Sequence != 1 || chain[1].Sequence != 2 {
		t.Fatalf("chain order wrong: %+v", chain)
	}
}

func TestAuditRepo_UniqueSequenceRejectsFork(t *testing.T) {
	repo, cleanup := newTestAuditRepo(t)
	defer cleanup()
	ctx := context.Background()

	lotID, tenantID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	r1 := sampleAudit(1, biz.GenesisHash, "hash1", lotID, tenantID, "粤B11111", "REC-1", now)
	if err := repo.Create(ctx, r1); err != nil {
		t.Fatalf("create r1: %v", err)
	}
	// A second record with the same (lot, sequence) must be rejected by the
	// unique chain index — this is what prevents a forked hash chain.
	fork := sampleAudit(1, biz.GenesisHash, "hash-fork", lotID, tenantID, "粤B99999", "REC-X", now)
	if err := repo.Create(ctx, fork); err == nil {
		t.Fatal("expected duplicate (lot, sequence) insert to be rejected")
	}
}

func TestAuditRepo_Filters(t *testing.T) {
	repo, cleanup := newTestAuditRepo(t)
	defer cleanup()
	ctx := context.Background()

	lotA, lotB, tenantID := uuid.New(), uuid.New(), uuid.New()
	now := time.Now().UTC()
	recs := []*biz.AuditLog{
		sampleAudit(1, biz.GenesisHash, "h1", lotA, tenantID, "粤B11111", "REC-1", now),
		sampleAudit(2, "h1", "h2", lotA, tenantID, "粤B22222", "REC-2", now.Add(time.Second)),
		sampleAudit(1, biz.GenesisHash, "h3", lotB, tenantID, "粤B33333", "REC-3", now.Add(2*time.Second)),
	}
	for _, r := range recs {
		if err := repo.Create(ctx, r); err != nil {
			t.Fatalf("create: %v", err)
		}
	}

	// Filter by lot.
	got, total, err := repo.List(ctx, biz.AuditQuery{TenantID: tenantID, LotID: lotA, Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("List by lot: %v", err)
	}
	if total != 2 || len(got) != 2 {
		t.Fatalf("expected 2 records for lotA, got total=%d len=%d", total, len(got))
	}

	// Filter by plate.
	got, total, err = repo.List(ctx, biz.AuditQuery{TenantID: tenantID, PlateNumber: "粤B33333", Page: 1, PageSize: 10})
	if err != nil {
		t.Fatalf("List by plate: %v", err)
	}
	if total != 1 || got[0].RecordID != "REC-3" {
		t.Fatalf("expected 1 record for plate, got total=%d %+v", total, got)
	}

	// GetByRecordID.
	byRec, err := repo.GetByRecordID(ctx, tenantID, "REC-1")
	if err != nil {
		t.Fatalf("GetByRecordID: %v", err)
	}
	if len(byRec) != 1 || byRec[0].RecordID != "REC-1" {
		t.Fatalf("expected REC-1, got %+v", byRec)
	}
}
