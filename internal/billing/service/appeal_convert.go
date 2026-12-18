package service

import (
	"encoding/json"
	"time"

	v1 "github.com/xuanyiying/smart-park/api/billing/v1"
	"github.com/xuanyiying/smart-park/internal/billing/biz"
)

// formatTime renders a timestamp as RFC3339 (empty for the zero value).
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// appealTicketToProto converts a domain appeal ticket to its wire form.
func appealTicketToProto(t *biz.AppealTicket) *v1.AppealTicket {
	if t == nil {
		return nil
	}
	out := &v1.AppealTicket{
		Id:          t.ID.String(),
		TenantId:    t.TenantID.String(),
		TicketNo:    t.TicketNo,
		RecordId:    t.RecordID,
		LotId:       t.LotID.String(),
		PlateNumber: t.PlateNumber,
		Status:      t.Status,
		Reason:      t.Reason,
		PackageHash: t.PackageHash,
		Handler:     t.Handler,
		Resolution:  t.Resolution,
		CreatedAt:   formatTime(t.CreatedAt),
		UpdatedAt:   formatTime(t.UpdatedAt),
	}
	if t.ResolvedAt != nil {
		out.ResolvedAt = formatTime(*t.ResolvedAt)
	}
	return out
}

func appealTicketsToProto(ts []*biz.AppealTicket) []*v1.AppealTicket {
	out := make([]*v1.AppealTicket, 0, len(ts))
	for _, t := range ts {
		out = append(out, appealTicketToProto(t))
	}
	return out
}

// appealPackageToProto converts the frozen evidence package. Decode failures
// of the input snapshot are non-fatal; the raw JSON is passed through.
func appealPackageToProto(p *biz.AppealPackage) *v1.AppealPackage {
	if p == nil {
		return nil
	}
	out := &v1.AppealPackage{
		PackageVersion: p.PackageVersion,
		TicketNo:       p.TicketNo,
		RecordId:       p.RecordID,
		LotId:          p.LotID,
		PlateNumber:    p.PlateNumber,
		VehicleType:    p.VehicleType,
		GeneratedAt:    p.GeneratedAt,
		EntryTime:      p.EntryTime,
		ExitTime:       p.ExitTime,
		BaseAmount:     p.BaseAmount,
		DiscountAmount: p.DiscountAmount,
		FinalAmount:    p.FinalAmount,
		Chain:          chainVerificationToProto(p.Chain),
	}
	for _, d := range p.Details {
		out.Details = append(out.Details, &v1.FeeDetail{
			Step:        int32(d.Step),
			Kind:        d.Kind,
			RuleId:      d.RuleID,
			RuleName:    d.RuleName,
			RuleType:    d.RuleType,
			Description: d.Description,
			Condition:   d.Condition,
			Actions:     d.Actions,
			Amount:      d.Amount,
			RunningBase: d.RunningBase,
			RunningDisc: d.RunningDisc,
		})
	}
	for _, s := range p.RuleSnapshots {
		out.RuleSnapshots = append(out.RuleSnapshots, &v1.RuleSnapshot{
			RuleId:     s.RuleID,
			RuleName:   s.RuleName,
			RuleType:   s.RuleType,
			Priority:   int32(s.Priority),
			Conditions: s.Conditions,
			Actions:    s.Actions,
			Matched:    s.Matched,
		})
	}
	for _, r := range p.AuditTrail {
		out.AuditTrail = append(out.AuditTrail, &v1.AppealAuditRef{
			Sequence:  r.Sequence,
			Hash:      r.Hash,
			PrevHash:  r.PrevHash,
			HashValid: r.HashValid,
		})
	}
	if p.Input != nil {
		if b, err := json.Marshal(p.Input); err == nil {
			out.InputJson = string(b)
		}
	}
	return out
}
