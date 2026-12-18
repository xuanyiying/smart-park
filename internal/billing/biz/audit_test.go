package biz

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func makeAudit(seq int64, prev string, amount int64, lotID uuid.UUID, created time.Time) *AuditLog {
	a := &AuditLog{
		ID:               uuid.New(),
		TenantID:         uuid.New(),
		LotID:            lotID,
		RecordID:         "REC-1",
		PlateNumber:      "粤B12345",
		VehicleType:      "small",
		EntryTime:        time.Unix(1700000000, 0),
		ExitTime:         time.Unix(1700003600, 0),
		BaseAmount:       amount,
		DiscountAmount:   0,
		FinalAmount:      amount,
		DetailsJSON:      `[{"step":1,"kind":"final","description":"结算","amount":` + itoa(amount) + `}]`,
		RuleSnapshotJSON: `[]`,
		InputJSON:        `{}`,
		Sequence:         seq,
		PrevHash:         prev,
		CreatedAt:        created,
	}
	h, _ := ComputeAuditHash(a)
	a.Hash = h
	return a
}

// itoa avoids strconv import noise in the literal above.
func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func TestComputeAuditHash_Deterministic(t *testing.T) {
	lotID := uuid.New()
	created := time.Unix(1700007200, 0)
	a := makeAudit(1, GenesisHash, 500, lotID, created)

	h1, err := ComputeAuditHash(a)
	if err != nil {
		t.Fatalf("ComputeAuditHash: %v", err)
	}
	h2, _ := ComputeAuditHash(a)
	if h1 != h2 {
		t.Fatal("hash must be deterministic")
	}
	if len(h1) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got %d", len(h1))
	}
}

func TestComputeAuditHash_AnyFieldChangeChangesHash(t *testing.T) {
	lotID := uuid.New()
	created := time.Unix(1700007200, 0)
	base := makeAudit(1, GenesisHash, 500, lotID, created)
	h, _ := ComputeAuditHash(base)

	tampered := *base
	tampered.FinalAmount = 1 // attacker changes the charged amount
	th, _ := ComputeAuditHash(&tampered)
	if th == h {
		t.Fatal("changing final_amount must change the hash")
	}

	tampered2 := *base
	tampered2.PlateNumber = "粤B99999"
	th2, _ := ComputeAuditHash(&tampered2)
	if th2 == h {
		t.Fatal("changing plate_number must change the hash")
	}
}

func TestVerifyAuditChain_ValidChain(t *testing.T) {
	lotID := uuid.New()
	base := time.Unix(1700007200, 0)

	r1 := makeAudit(1, GenesisHash, 500, lotID, base)
	r2 := makeAudit(2, r1.Hash, 300, lotID, base.Add(time.Second))
	r3 := makeAudit(3, r2.Hash, 800, lotID, base.Add(2*time.Second))

	res := VerifyAuditChain(lotID, []*AuditLog{r1, r2, r3})
	if !res.Valid {
		t.Fatalf("expected valid chain, got broken at %d: %s", res.BrokenAt, res.Reason)
	}
	if res.Total != 3 {
		t.Fatalf("expected total 3, got %d", res.Total)
	}
	if res.BrokenAt != 0 {
		t.Fatalf("valid chain must have BrokenAt=0, got %d", res.BrokenAt)
	}
}

func TestVerifyAuditChain_DetectsTampering(t *testing.T) {
	lotID := uuid.New()
	base := time.Unix(1700007200, 0)

	r1 := makeAudit(1, GenesisHash, 500, lotID, base)
	r2 := makeAudit(2, r1.Hash, 300, lotID, base.Add(time.Second))

	// Attacker edits record 2's stored amount but cannot recompute the chain
	// hash that downstream records depend on.
	r2.FinalAmount = 1
	res := VerifyAuditChain(lotID, []*AuditLog{r1, r2})
	if res.Valid {
		t.Fatal("expected tampering to be detected")
	}
	if res.BrokenAt != 2 {
		t.Fatalf("expected break at record 2, got %d", res.BrokenAt)
	}
}

func TestVerifyAuditChain_DetectsDeletedMiddleRecord(t *testing.T) {
	lotID := uuid.New()
	base := time.Unix(1700007200, 0)

	r1 := makeAudit(1, GenesisHash, 500, lotID, base)
	r2 := makeAudit(2, r1.Hash, 300, lotID, base.Add(time.Second))
	r3 := makeAudit(3, r2.Hash, 800, lotID, base.Add(2*time.Second))

	// Remove r2: r3.prev_hash still points to r2.hash, so continuity fails.
	res := VerifyAuditChain(lotID, []*AuditLog{r1, r3})
	if res.Valid {
		t.Fatal("expected deleted record to be detected")
	}
	if res.BrokenAt != 2 {
		t.Fatalf("expected break at position 2, got %d", res.BrokenAt)
	}
}

func TestVerifyAuditChain_EmptyChainIsValid(t *testing.T) {
	lotID := uuid.New()
	res := VerifyAuditChain(lotID, nil)
	if !res.Valid || res.Total != 0 {
		t.Fatalf("empty chain should be valid with 0 records: %+v", res)
	}
}

func TestVerifyAuditChain_OrderIndependent(t *testing.T) {
	lotID := uuid.New()
	base := time.Unix(1700007200, 0)
	r1 := makeAudit(1, GenesisHash, 500, lotID, base)
	r2 := makeAudit(2, r1.Hash, 300, lotID, base.Add(time.Second))
	r3 := makeAudit(3, r2.Hash, 800, lotID, base.Add(2*time.Second))

	// Deliberately shuffled input; VerifyAuditChain sorts by sequence.
	res := VerifyAuditChain(lotID, []*AuditLog{r3, r1, r2})
	if !res.Valid {
		t.Fatalf("verification should sort by sequence: %s", res.Reason)
	}
}
