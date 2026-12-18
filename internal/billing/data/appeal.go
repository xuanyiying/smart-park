package data

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/xuanyiying/smart-park/internal/billing/biz"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent"
	"github.com/xuanyiying/smart-park/internal/billing/data/ent/billingappealticket"
	"github.com/xuanyiying/smart-park/pkg/database"
)

type appealTicketRepo struct {
	data *Data
}

// NewAppealTicketRepo creates the appeal ticket repository.
func NewAppealTicketRepo(data *Data) biz.AppealTicketRepo {
	return &appealTicketRepo{data: data}
}

func (r *appealTicketRepo) clientFromCtx(ctx context.Context) *ent.Client {
	if tx, ok := database.TxFromCtx(ctx).(*ent.Tx); ok {
		return tx.Client()
	}
	return r.data.db
}

func (r *appealTicketRepo) Create(ctx context.Context, t *biz.AppealTicket) error {
	create := r.clientFromCtx(ctx).BillingAppealTicket.Create().
		SetID(t.ID).
		SetTenantID(t.TenantID).
		SetTicketNo(t.TicketNo).
		SetLotID(t.LotID).
		SetRecordID(t.RecordID).
		SetPlateNumber(t.PlateNumber).
		SetStatus(t.Status).
		SetReason(t.Reason).
		SetPackageJSON(t.PackageJSON).
		SetPackageHash(t.PackageHash).
		SetHandler(t.Handler).
		SetResolution(t.Resolution).
		SetCreatedAt(t.CreatedAt).
		SetUpdatedAt(t.UpdatedAt)
	if t.ResolvedAt != nil {
		create.SetResolvedAt(*t.ResolvedAt)
	}
	if _, err := create.Save(ctx); err != nil {
		return fmt.Errorf("insert appeal ticket (no=%s): %w", t.TicketNo, err)
	}
	return nil
}

func (r *appealTicketRepo) GetByTicketNo(ctx context.Context, tenantID uuid.UUID, ticketNo string) (*biz.AppealTicket, error) {
	q := r.clientFromCtx(ctx).BillingAppealTicket.Query().
		Where(billingappealticket.TicketNo(ticketNo))
	if tenantID != uuid.Nil {
		q.Where(billingappealticket.TenantID(tenantID))
	}
	rec, err := q.Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return toBizAppealTicket(rec), nil
}

func (r *appealTicketRepo) List(ctx context.Context, q biz.AppealQuery) ([]*biz.AppealTicket, int64, error) {
	query := r.clientFromCtx(ctx).BillingAppealTicket.Query()
	if q.TenantID != uuid.Nil {
		query.Where(billingappealticket.TenantID(q.TenantID))
	}
	if q.Status != "" {
		query.Where(billingappealticket.Status(q.Status))
	}
	if q.RecordID != "" {
		query.Where(billingappealticket.RecordID(q.RecordID))
	}
	if q.PlateNumber != "" {
		query.Where(billingappealticket.PlateNumber(q.PlateNumber))
	}
	if !q.From.IsZero() {
		query.Where(billingappealticket.CreatedAtGTE(q.From))
	}
	if !q.To.IsZero() {
		query.Where(billingappealticket.CreatedAtLTE(q.To))
	}

	total, err := query.Count(ctx)
	if err != nil {
		return nil, 0, err
	}
	offset := (q.Page - 1) * q.PageSize
	recs, err := query.
		Order(ent.Desc(billingappealticket.FieldCreatedAt)).
		Offset(offset).
		Limit(q.PageSize).
		All(ctx)
	if err != nil {
		return nil, 0, err
	}
	return toBizAppealTickets(recs), int64(total), nil
}

func (r *appealTicketRepo) Update(ctx context.Context, t *biz.AppealTicket) error {
	update := r.clientFromCtx(ctx).BillingAppealTicket.UpdateOneID(t.ID).
		SetStatus(t.Status).
		SetHandler(t.Handler).
		SetResolution(t.Resolution).
		SetUpdatedAt(t.UpdatedAt)
	if t.ResolvedAt != nil {
		update.SetResolvedAt(*t.ResolvedAt)
	}
	if _, err := update.Save(ctx); err != nil {
		return fmt.Errorf("update appeal ticket (no=%s): %w", t.TicketNo, err)
	}
	return nil
}

func toBizAppealTickets(recs []*ent.BillingAppealTicket) []*biz.AppealTicket {
	out := make([]*biz.AppealTicket, 0, len(recs))
	for _, rec := range recs {
		out = append(out, toBizAppealTicket(rec))
	}
	return out
}

func toBizAppealTicket(r *ent.BillingAppealTicket) *biz.AppealTicket {
	return &biz.AppealTicket{
		ID:          r.ID,
		TenantID:    r.TenantID,
		TicketNo:    r.TicketNo,
		LotID:       r.LotID,
		RecordID:    r.RecordID,
		PlateNumber: r.PlateNumber,
		Status:      r.Status,
		Reason:      r.Reason,
		PackageJSON: r.PackageJSON,
		PackageHash: r.PackageHash,
		Handler:     r.Handler,
		Resolution:  r.Resolution,
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
		ResolvedAt:  r.ResolvedAt,
	}
}

// ensure the interface is satisfied at compile time.
var _ biz.AppealTicketRepo = (*appealTicketRepo)(nil)
