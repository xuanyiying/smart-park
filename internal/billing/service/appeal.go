package service

import (
	"context"
	"time"

	v1 "github.com/xuanyiying/smart-park/api/billing/v1"
	"github.com/xuanyiying/smart-park/internal/billing/biz"
)

// appealDisabled returns an AppealUseCase or nil with a flag. Keeping the
// guard in one place avoids nil-pointer panics when appeals are not wired.
func (s *BillingService) requireAppeal() (*biz.AppealUseCase, bool) {
	return s.appealUC, s.appealUC != nil
}

// CreateAppealTicket handles opening a dispute for a bill.
func (s *BillingService) CreateAppealTicket(ctx context.Context, req *v1.CreateAppealTicketRequest) (*v1.CreateAppealTicketResponse, error) {
	uc, ok := s.requireAppeal()
	if !ok {
		return &v1.CreateAppealTicketResponse{Code: 503, Message: "申诉工单功能未启用"}, nil
	}
	tenantID := resolveTenant(ctx, req.TenantId)
	ticket, err := uc.CreateTicket(ctx, tenantID, req.RecordId, req.Reason, req.PlateNumber)
	if err != nil {
		s.log.WithContext(ctx).Warnf("CreateAppealTicket failed: %v", err)
		return &v1.CreateAppealTicketResponse{Code: 400, Message: err.Error()}, nil
	}
	return &v1.CreateAppealTicketResponse{
		Code:    0,
		Message: "success",
		Data:    appealTicketToProto(ticket),
	}, nil
}

// GetAppealTicket handles fetching one ticket by ticket number.
func (s *BillingService) GetAppealTicket(ctx context.Context, req *v1.GetAppealTicketRequest) (*v1.GetAppealTicketResponse, error) {
	uc, ok := s.requireAppeal()
	if !ok {
		return &v1.GetAppealTicketResponse{Code: 503, Message: "申诉工单功能未启用"}, nil
	}
	tenantID := resolveTenant(ctx, req.TenantId)
	ticket, err := uc.GetTicket(ctx, tenantID, req.TicketNo)
	if err != nil {
		s.log.WithContext(ctx).Warnf("GetAppealTicket failed: %v", err)
		return &v1.GetAppealTicketResponse{Code: 400, Message: err.Error()}, nil
	}
	if ticket == nil {
		return &v1.GetAppealTicketResponse{Code: 404, Message: "工单不存在"}, nil
	}
	return &v1.GetAppealTicketResponse{Code: 0, Message: "success", Data: appealTicketToProto(ticket)}, nil
}

// ListAppealTickets handles paginated ticket queries.
func (s *BillingService) ListAppealTickets(ctx context.Context, req *v1.ListAppealTicketsRequest) (*v1.ListAppealTicketsResponse, error) {
	uc, ok := s.requireAppeal()
	if !ok {
		return &v1.ListAppealTicketsResponse{Code: 503, Message: "申诉工单功能未启用"}, nil
	}
	q := biz.AppealQuery{
		TenantID:    resolveTenant(ctx, req.TenantId),
		Status:      req.Status,
		RecordID:    req.RecordId,
		PlateNumber: req.PlateNumber,
		Page:        int(req.Page),
		PageSize:    int(req.PageSize),
	}
	if req.From > 0 {
		q.From = time.Unix(req.From, 0)
	}
	if req.To > 0 {
		q.To = time.Unix(req.To, 0)
	}
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize < 1 || q.PageSize > 100 {
		q.PageSize = 20
	}
	tickets, total, err := uc.ListTickets(ctx, q)
	if err != nil {
		s.log.WithContext(ctx).Warnf("ListAppealTickets failed: %v", err)
		return &v1.ListAppealTicketsResponse{Code: 400, Message: err.Error()}, nil
	}
	return &v1.ListAppealTicketsResponse{
		Code:     0,
		Message:  "success",
		Data:     appealTicketsToProto(tickets),
		Total:    total,
		Page:     int32(q.Page),
		PageSize: int32(q.PageSize),
	}, nil
}

// UpdateAppealTicketStatus handles lifecycle transitions.
func (s *BillingService) UpdateAppealTicketStatus(ctx context.Context, req *v1.UpdateAppealTicketStatusRequest) (*v1.UpdateAppealTicketStatusResponse, error) {
	uc, ok := s.requireAppeal()
	if !ok {
		return &v1.UpdateAppealTicketStatusResponse{Code: 503, Message: "申诉工单功能未启用"}, nil
	}
	tenantID := resolveTenant(ctx, req.TenantId)
	ticket, err := uc.UpdateStatus(ctx, tenantID, req.TicketNo, req.Status, req.Handler, req.Resolution)
	if err != nil {
		s.log.WithContext(ctx).Warnf("UpdateAppealTicketStatus failed: %v", err)
		return &v1.UpdateAppealTicketStatusResponse{Code: 400, Message: err.Error()}, nil
	}
	return &v1.UpdateAppealTicketStatusResponse{
		Code: 0, Message: "success", Data: appealTicketToProto(ticket),
	}, nil
}

// ExportAppealPackage handles one-click evidence export.
func (s *BillingService) ExportAppealPackage(ctx context.Context, req *v1.ExportAppealPackageRequest) (*v1.ExportAppealPackageResponse, error) {
	uc, ok := s.requireAppeal()
	if !ok {
		return &v1.ExportAppealPackageResponse{Code: 503, Message: "申诉工单功能未启用"}, nil
	}
	tenantID := resolveTenant(ctx, req.TenantId)
	ticket, pkg, sealValid, err := uc.ExportPackage(ctx, tenantID, req.TicketNo)
	if err != nil {
		s.log.WithContext(ctx).Warnf("ExportAppealPackage failed: %v", err)
		return &v1.ExportAppealPackageResponse{Code: 400, Message: err.Error()}, nil
	}
	msg := "success"
	if !sealValid {
		msg = "警告：证据包封签校验失败，内容可能已被篡改"
	}
	return &v1.ExportAppealPackageResponse{
		Code:        0,
		Message:     msg,
		Data:        appealPackageToProto(pkg),
		PackageHash: ticket.PackageHash,
		SealValid:   sealValid,
		Markdown:    biz.RenderAppealPackageMarkdown(ticket, pkg, sealValid),
	}, nil
}
