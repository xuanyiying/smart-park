// Package service provides gRPC service implementation for the billing service.
package service

import (
	"context"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/uuid"

	v1 "github.com/xuanyiying/smart-park/api/billing/v1"
	"github.com/xuanyiying/smart-park/internal/billing/biz"
	"github.com/xuanyiying/smart-park/pkg/tenant"
)

// BillingService implements the BillingService gRPC service.
type BillingService struct {
	v1.UnimplementedBillingServiceServer

	uc       *biz.BillingUseCase
	appealUC *biz.AppealUseCase
	log      *log.Helper
}

// BillingServiceOption configures optional BillingService dependencies.
type BillingServiceOption func(*BillingService)

// WithAppeal enables appeal-ticket endpoints on the service.
func WithAppeal(appealUC *biz.AppealUseCase) BillingServiceOption {
	return func(s *BillingService) {
		if appealUC != nil {
			s.appealUC = appealUC
		}
	}
}

// NewBillingService creates a new BillingService.
func NewBillingService(uc *biz.BillingUseCase, logger log.Logger, opts ...BillingServiceOption) *BillingService {
	s := &BillingService{
		uc:  uc,
		log: log.NewHelper(logger),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// CalculateFee handles calculate fee request.
func (s *BillingService) CalculateFee(ctx context.Context, req *v1.CalculateFeeRequest) (*v1.CalculateFeeResponse, error) {
	// Internal gRPC callers run without a tenant middleware, so bind the
	// tenant carried in the request to the context before calculation. The
	// audit record appended by CalculateFee reads the tenant from this context.
	if tenantID := resolveTenant(ctx, req.TenantId); tenantID != uuid.Nil {
		ctx = tenant.WithTenant(ctx, &tenant.TenantInfo{ID: tenantID})
	}
	data, err := s.uc.CalculateFee(ctx, req)
	if err != nil {
		s.log.WithContext(ctx).Errorf("CalculateFee failed: %v", err)
		return &v1.CalculateFeeResponse{
			Code:    500,
			Message: "计算费用失败",
		}, nil
	}

	return &v1.CalculateFeeResponse{
		Code:    0,
		Message: "success",
		Data:    data,
	}, nil
}

// CreateBillingRule handles create billing rule request.
func (s *BillingService) CreateBillingRule(ctx context.Context, req *v1.CreateBillingRuleRequest) (*v1.CreateBillingRuleResponse, error) {
	rule, err := s.uc.CreateBillingRule(ctx, req)
	if err != nil {
		s.log.WithContext(ctx).Errorf("CreateBillingRule failed: %v", err)
		return &v1.CreateBillingRuleResponse{
			Code:    500,
			Message: "创建计费规则失败",
		}, nil
	}

	return &v1.CreateBillingRuleResponse{
		Code:    0,
		Message: "success",
		Data:    rule,
	}, nil
}

// UpdateBillingRule handles update billing rule request.
func (s *BillingService) UpdateBillingRule(ctx context.Context, req *v1.UpdateBillingRuleRequest) (*v1.UpdateBillingRuleResponse, error) {
	if err := s.uc.UpdateBillingRule(ctx, req); err != nil {
		s.log.WithContext(ctx).Errorf("UpdateBillingRule failed: %v", err)
		return &v1.UpdateBillingRuleResponse{
			Code:    500,
			Message: "更新计费规则失败",
		}, nil
	}

	return &v1.UpdateBillingRuleResponse{
		Code:    0,
		Message: "success",
	}, nil
}

// DeleteBillingRule handles delete billing rule request.
func (s *BillingService) DeleteBillingRule(ctx context.Context, req *v1.DeleteBillingRuleRequest) (*v1.DeleteBillingRuleResponse, error) {
	if err := s.uc.DeleteBillingRule(ctx, req); err != nil {
		s.log.WithContext(ctx).Errorf("DeleteBillingRule failed: %v", err)
		return &v1.DeleteBillingRuleResponse{
			Code:    500,
			Message: "删除计费规则失败",
		}, nil
	}

	return &v1.DeleteBillingRuleResponse{
		Code:    0,
		Message: "success",
	}, nil
}

// GetBillingRules handles get billing rules request.
func (s *BillingService) GetBillingRules(ctx context.Context, req *v1.GetBillingRulesRequest) (*v1.GetBillingRulesResponse, error) {
	rules, err := s.uc.GetBillingRules(ctx, req)
	if err != nil {
		s.log.WithContext(ctx).Errorf("GetBillingRules failed: %v", err)
		return &v1.GetBillingRulesResponse{
			Code:    500,
			Message: "获取计费规则失败",
		}, nil
	}

	return &v1.GetBillingRulesResponse{
		Code:    0,
		Message: "success",
		Data:    rules,
	}, nil
}

// resolveTenant prefers an explicit tenant_id from the request and falls back
// to the authenticated context. This lets admin tools query across tenants
// while ordinary callers stay scoped to their own data.
func resolveTenant(ctx context.Context, explicit string) uuid.UUID {
	if explicit != "" {
		if id, err := uuid.Parse(explicit); err == nil {
			return id
		}
	}
	return tenant.TenantIDFromCtx(ctx)
}

// GetBillDetail handles full bill-detail (audit trail) requests.
func (s *BillingService) GetBillDetail(ctx context.Context, req *v1.GetBillDetailRequest) (*v1.GetBillDetailResponse, error) {
	tenantID := resolveTenant(ctx, req.TenantId)
	logs, err := s.uc.GetBillDetail(ctx, tenantID, req.RecordId)
	if err != nil {
		s.log.WithContext(ctx).Warnf("GetBillDetail failed: %v", err)
		return &v1.GetBillDetailResponse{Code: 400, Message: err.Error()}, nil
	}
	return &v1.GetBillDetailResponse{
		Code:    0,
		Message: "success",
		Data:    auditLogsToProto(logs),
	}, nil
}

// ListAuditLogs handles paginated audit log queries.
func (s *BillingService) ListAuditLogs(ctx context.Context, req *v1.ListAuditLogsRequest) (*v1.ListAuditLogsResponse, error) {
	q := biz.AuditQuery{
		TenantID:    resolveTenant(ctx, req.TenantId),
		PlateNumber: req.PlateNumber,
		RecordID:    req.RecordId,
		Page:        int(req.Page),
		PageSize:    int(req.PageSize),
	}
	if req.LotId != "" {
		if id, err := uuid.Parse(req.LotId); err == nil {
			q.LotID = id
		} else {
			return &v1.ListAuditLogsResponse{Code: 400, Message: "lot_id 无效"}, nil
		}
	}
	if req.From > 0 {
		q.From = time.Unix(req.From, 0)
	}
	if req.To > 0 {
		q.To = time.Unix(req.To, 0)
	}
	// Normalize pagination here so the echoed values match what was applied.
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize < 1 || q.PageSize > 100 {
		q.PageSize = 20
	}

	logs, total, err := s.uc.ListAuditLogs(ctx, q)
	if err != nil {
		s.log.WithContext(ctx).Warnf("ListAuditLogs failed: %v", err)
		return &v1.ListAuditLogsResponse{Code: 400, Message: err.Error()}, nil
	}
	return &v1.ListAuditLogsResponse{
		Code:     0,
		Message:  "success",
		Data:     auditLogsToProto(logs),
		Total:    total,
		Page:     int32(q.Page),
		PageSize: int32(q.PageSize),
	}, nil
}

// VerifyAuditChain handles hash-chain integrity verification requests.
func (s *BillingService) VerifyAuditChain(ctx context.Context, req *v1.VerifyAuditChainRequest) (*v1.VerifyAuditChainResponse, error) {
	tenantID := resolveTenant(ctx, req.TenantId)
	lotID, err := uuid.Parse(req.LotId)
	if err != nil {
		return &v1.VerifyAuditChainResponse{Code: 400, Message: "lot_id 无效"}, nil
	}
	result, err := s.uc.VerifyAuditChain(ctx, tenantID, lotID)
	if err != nil {
		s.log.WithContext(ctx).Warnf("VerifyAuditChain failed: %v", err)
		return &v1.VerifyAuditChainResponse{Code: 400, Message: err.Error()}, nil
	}
	msg := "审计链完整，未检测到篡改"
	if !result.Valid {
		msg = result.Reason
	}
	return &v1.VerifyAuditChainResponse{
		Code:    0,
		Message: msg,
		Data:    chainVerificationToProto(result),
	}, nil
}
