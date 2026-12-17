package service

import (
	"encoding/json"
	"time"

	v1 "github.com/xuanyiying/smart-park/api/billing/v1"
	"github.com/xuanyiying/smart-park/internal/billing/biz"
)

// auditLogToProto converts a domain audit record to its wire representation,
// decoding the stored JSON snapshots into structured messages. Decode failures
// are non-fatal: the raw JSON is still returned in InputJSON so nothing is lost.
func auditLogToProto(a *biz.AuditLog) *v1.AuditRecord {
	rec := &v1.AuditRecord{
		Id:             a.ID.String(),
		TenantId:       a.TenantID.String(),
		LotId:          a.LotID.String(),
		RecordId:       a.RecordID,
		PlateNumber:    a.PlateNumber,
		VehicleType:    a.VehicleType,
		EntryTime:      a.EntryTime.Unix(),
		ExitTime:       a.ExitTime.Unix(),
		BaseAmount:     a.BaseAmount,
		DiscountAmount: a.DiscountAmount,
		FinalAmount:    a.FinalAmount,
		InputJson:      a.InputJSON,
		Sequence:       a.Sequence,
		PrevHash:       a.PrevHash,
		Hash:           a.Hash,
		CreatedAt:      a.CreatedAt.UTC().Format(time.RFC3339),
	}

	var details []biz.FeeDetail
	if json.Unmarshal([]byte(a.DetailsJSON), &details) == nil {
		for _, d := range details {
			rec.Details = append(rec.Details, &v1.FeeDetail{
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
	}

	var snapshots []biz.RuleSnapshot
	if json.Unmarshal([]byte(a.RuleSnapshotJSON), &snapshots) == nil {
		for _, s := range snapshots {
			rec.RuleSnapshots = append(rec.RuleSnapshots, &v1.RuleSnapshot{
				RuleId:     s.RuleID,
				RuleName:   s.RuleName,
				RuleType:   s.RuleType,
				Priority:   int32(s.Priority),
				Conditions: s.Conditions,
				Actions:    s.Actions,
				Matched:    s.Matched,
			})
		}
	}

	return rec
}

func auditLogsToProto(logs []*biz.AuditLog) []*v1.AuditRecord {
	out := make([]*v1.AuditRecord, 0, len(logs))
	for _, a := range logs {
		out = append(out, auditLogToProto(a))
	}
	return out
}

func chainVerificationToProto(v *biz.ChainVerification) *v1.ChainVerification {
	if v == nil {
		return nil
	}
	return &v1.ChainVerification{
		LotId:    v.LotID.String(),
		Total:    int32(v.Total),
		Valid:    v.Valid,
		BrokenAt: int32(v.BrokenAt),
		Reason:   v.Reason,
	}
}
