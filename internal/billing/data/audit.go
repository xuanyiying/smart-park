package data

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/xuanyiying/smart-park/internal/billing/biz"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent/billingauditlog"
	"github.com/xuanyiying/smart-park/pkg/database"
)

type auditLogRepo struct {
	data *Data
}

// NewAuditLogRepo creates the append-only audit log repository.
func NewAuditLogRepo(data *Data) biz.AuditLogRepo {
	return &auditLogRepo{data: data}
}

func (r *auditLogRepo) clientFromCtx(ctx context.Context) *ent.Client {
	if tx, ok := database.TxFromCtx(ctx).(*ent.Tx); ok {
		return tx.Client()
	}
	return r.data.db
}

// Latest returns the highest-sequence record for a lot, or nil when the chain
// is empty. Both tenant and lot are used so one lot cannot inherit another
// lot's (or tenant's) chain head.
func (r *auditLogRepo) Latest(ctx context.Context, tenantID, lotID uuid.UUID) (*biz.AuditLog, error) {
	q := r.clientFromCtx(ctx).BillingAuditLog.Query().
		Where(billingauditlog.LotID(lotID))
	if tenantID != uuid.Nil {
		q.Where(billingauditlog.TenantID(tenantID))
	}
	rec, err := q.
		Order(ent.Desc(billingauditlog.FieldSequence)).
		First(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return toBizAuditLog(rec), nil
}

// Create inserts one append-only record. The unique (tenant, lot, sequence)
// index makes a concurrent duplicate insert fail rather than fork the chain.
func (r *auditLogRepo) Create(ctx context.Context, log *biz.AuditLog) error {
	_, err := r.clientFromCtx(ctx).BillingAuditLog.Create().
		SetID(log.ID).
		SetTenantID(log.TenantID).
		SetLotID(log.LotID).
		SetRecordID(log.RecordID).
		SetPlateNumber(log.PlateNumber).
		SetVehicleType(log.VehicleType).
		SetEntryTime(log.EntryTime.Unix()).
		SetExitTime(log.ExitTime.Unix()).
		SetBaseAmount(log.BaseAmount).
		SetDiscountAmount(log.DiscountAmount).
		SetFinalAmount(log.FinalAmount).
		SetDetailsJSON(log.DetailsJSON).
		SetRuleSnapshotJSON(log.RuleSnapshotJSON).
		SetInputJSON(log.InputJSON).
		SetSequence(log.Sequence).
		SetPrevHash(log.PrevHash).
		SetHash(log.Hash).
		SetCreatedAt(log.CreatedAt).
		Save(ctx)
	if err != nil {
		return fmt.Errorf("insert audit log (lot=%s seq=%d): %w", log.LotID, log.Sequence, err)
	}
	return nil
}

func (r *auditLogRepo) GetByRecordID(ctx context.Context, tenantID uuid.UUID, recordID string) ([]*biz.AuditLog, error) {
	q := r.clientFromCtx(ctx).BillingAuditLog.Query().
		Where(billingauditlog.RecordID(recordID))
	if tenantID != uuid.Nil {
		q.Where(billingauditlog.TenantID(tenantID))
	}
	recs, err := q.Order(ent.Desc(billingauditlog.FieldSequence)).All(ctx)
	if err != nil {
		return nil, err
	}
	return toBizAuditLogs(recs), nil
}

func (r *auditLogRepo) List(ctx context.Context, q biz.AuditQuery) ([]*biz.AuditLog, int64, error) {
	query := r.clientFromCtx(ctx).BillingAuditLog.Query()
	if q.TenantID != uuid.Nil {
		query.Where(billingauditlog.TenantID(q.TenantID))
	}
	if q.LotID != uuid.Nil {
		query.Where(billingauditlog.LotID(q.LotID))
	}
	if q.PlateNumber != "" {
		query.Where(billingauditlog.PlateNumber(q.PlateNumber))
	}
	if q.RecordID != "" {
		query.Where(billingauditlog.RecordID(q.RecordID))
	}
	if !q.From.IsZero() {
		query.Where(billingauditlog.CreatedAtGTE(q.From))
	}
	if !q.To.IsZero() {
		query.Where(billingauditlog.CreatedAtLTE(q.To))
	}

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	offset := (q.Page - 1) * q.PageSize
	recs, err := query.
		Order(ent.Desc(billingauditlog.FieldCreatedAt), ent.Desc(billingauditlog.FieldSequence)).
		Offset(offset).
		Limit(q.PageSize).
		All(ctx)
	if err != nil {
		return nil, 0, err
	}
	return toBizAuditLogs(recs), int64(total), nil
}

func (r *auditLogRepo) ListChain(ctx context.Context, tenantID, lotID uuid.UUID) ([]*biz.AuditLog, error) {
	q := r.clientFromCtx(ctx).BillingAuditLog.Query().
		Where(billingauditlog.LotID(lotID))
	if tenantID != uuid.Nil {
		q.Where(billingauditlog.TenantID(tenantID))
	}
	recs, err := q.Order(ent.Asc(billingauditlog.FieldSequence)).All(ctx)
	if err != nil {
		return nil, err
	}
	return toBizAuditLogs(recs), nil
}

func toBizAuditLogs(recs []*ent.BillingAuditLog) []*biz.AuditLog {
	out := make([]*biz.AuditLog, 0, len(recs))
	for _, rec := range recs {
		out = append(out, toBizAuditLog(rec))
	}
	return out
}

func toBizAuditLog(r *ent.BillingAuditLog) *biz.AuditLog {
	return &biz.AuditLog{
		ID:               r.ID,
		TenantID:         r.TenantID,
		LotID:            r.LotID,
		RecordID:         r.RecordID,
		PlateNumber:      r.PlateNumber,
		VehicleType:      r.VehicleType,
		EntryTime:        time.Unix(r.EntryTime, 0),
		ExitTime:         time.Unix(r.ExitTime, 0),
		BaseAmount:       r.BaseAmount,
		DiscountAmount:   r.DiscountAmount,
		FinalAmount:      r.FinalAmount,
		DetailsJSON:      r.DetailsJSON,
		RuleSnapshotJSON: r.RuleSnapshotJSON,
		InputJSON:        r.InputJSON,
		Sequence:         r.Sequence,
		PrevHash:         r.PrevHash,
		Hash:             r.Hash,
		CreatedAt:        r.CreatedAt,
	}
}

// ensure the interface is satisfied at compile time.
var _ biz.AuditLogRepo = (*auditLogRepo)(nil)
