// Package billing provides client for billing service.
package billing

import (
	"context"

	"github.com/go-kratos/kratos/v2/log"

	billingv1 "github.com/xuanyiying/smart-park/api/billing/v1"
	"github.com/xuanyiying/smart-park/pkg/tenant"
)

// Client defines the interface for billing service client.
type Client interface {
	CalculateFee(ctx context.Context, recordID string, lotID string, entryTime, exitTime int64, vehicleType string) (*FeeResult, error)
}

// FeeResult represents the fee calculation result. Amounts are in cents (分).
type FeeResult struct {
	BaseAmount     int64
	DiscountAmount int64
	FinalAmount    int64
}

// billingClient implements Client interface.
type billingClient struct {
	client billingv1.BillingServiceClient
	log    *log.Helper
}

// NewClient creates a new billing client.
func NewClient(client billingv1.BillingServiceClient, logger log.Logger) Client {
	return &billingClient{
		client: client,
		log:    log.NewHelper(logger),
	}
}

// CalculateFee calculates parking fee via billing service.
func (c *billingClient) CalculateFee(ctx context.Context, recordID string, lotID string, entryTime, exitTime int64, vehicleType string) (*FeeResult, error) {
	// The billing service runs without a tenant middleware on its internal
	// gRPC server, so it cannot derive the tenant from transport metadata.
	// Forward it explicitly from the authenticated vehicle context so the
	// immutable audit record is written under the correct tenant.
	tenantID := tenant.TenantIDFromCtx(ctx)
	resp, err := c.client.CalculateFee(ctx, &billingv1.CalculateFeeRequest{
		RecordId:    recordID,
		LotId:       lotID,
		EntryTime:   entryTime,
		ExitTime:    exitTime,
		VehicleType: vehicleType,
		TenantId:    tenantID.String(),
	})
	if err != nil {
		c.log.WithContext(ctx).Errorf("failed to calculate fee: %v", err)
		return nil, err
	}

	return &FeeResult{
		BaseAmount:     resp.Data.BaseAmount,
		DiscountAmount: resp.Data.DiscountAmount,
		FinalAmount:    resp.Data.FinalAmount,
	}, nil
	// The billing service already reports cents, so no 元→分 conversion happens
	// here; resp.Data fields are int64.
}
