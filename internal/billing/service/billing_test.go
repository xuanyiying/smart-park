package service

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/xuanyiying/smart-park/pkg/tenant"
)

func TestResolveTenant(t *testing.T) {
	ctxTenant := uuid.New()
	ctx := tenant.WithTenant(context.Background(), &tenant.TenantInfo{ID: ctxTenant})

	t.Run("explicit wins over context", func(t *testing.T) {
		explicit := uuid.New()
		got := resolveTenant(ctx, explicit.String())
		if got != explicit {
			t.Fatalf("resolveTenant=%s, want explicit %s", got, explicit)
		}
	})

	t.Run("falls back to context", func(t *testing.T) {
		got := resolveTenant(ctx, "")
		if got != ctxTenant {
			t.Fatalf("resolveTenant=%s, want context %s", got, ctxTenant)
		}
	})

	t.Run("invalid explicit falls back to context", func(t *testing.T) {
		got := resolveTenant(ctx, "not-a-uuid")
		if got != ctxTenant {
			t.Fatalf("resolveTenant=%s, want context %s", got, ctxTenant)
		}
	})

	t.Run("nil when neither present", func(t *testing.T) {
		got := resolveTenant(context.Background(), "")
		if got != uuid.Nil {
			t.Fatalf("resolveTenant=%s, want uuid.Nil", got)
		}
	})
}
