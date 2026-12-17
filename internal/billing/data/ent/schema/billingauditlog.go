package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// BillingAuditLog is an append-only, tamper-evident record of one fee
// calculation. Records are never updated or deleted through the application;
// the hash chain (prev_hash -> hash) makes any offline mutation detectable.
type BillingAuditLog struct {
	ent.Schema
}

func (BillingAuditLog) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("id", uuid.UUID{}).
			Default(uuid.New).
			Immutable().
			StorageKey("id"),
		field.UUID("tenant_id", uuid.UUID{}).
			Immutable().
			Comment("租户ID"),
		field.UUID("lot_id", uuid.UUID{}).
			Immutable().
			Comment("停车场ID"),
		field.String("record_id").
			MaxLen(128).
			NotEmpty().
			Immutable().
			Comment("通行/计费记录ID"),
		field.String("plate_number").
			MaxLen(32).
			NotEmpty().
			Immutable().
			Comment("车牌号"),
		field.String("vehicle_type").
			MaxLen(32).
			Immutable().
			Comment("车辆类型"),
		field.Int64("entry_time").
			Immutable().
			Comment("入场时间(unix秒)"),
		field.Int64("exit_time").
			Immutable().
			Comment("出场时间(unix秒)"),
		field.Int64("base_amount").
			Immutable().
			Comment("基础金额(分)"),
		field.Int64("discount_amount").
			Immutable().
			Comment("优惠金额(分)"),
		field.Int64("final_amount").
			Immutable().
			Comment("应收金额(分)"),
		field.Text("details_json").
			Immutable().
			Comment("逐步计费明细JSON"),
		field.Text("rule_snapshot_json").
			Immutable().
			Comment("计费时规则快照JSON"),
		field.Text("input_json").
			Immutable().
			Comment("计费输入快照JSON"),
		field.Int64("sequence").
			Min(1).
			Immutable().
			Comment("车场内单调递增序号，从1开始"),
		field.String("prev_hash").
			MaxLen(64).
			Immutable().
			Comment("前一条记录哈希，创世为GENESIS"),
		field.String("hash").
			MaxLen(64).
			Immutable().
			Comment("本条SHA-256哈希"),
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
	}
}

func (BillingAuditLog) Indexes() []ent.Index {
	return []ent.Index{
		// 租户隔离查询
		index.Fields("tenant_id"),
		// 按记录查完整账单明细
		index.Fields("tenant_id", "record_id").StorageKey("idx_billing_audit_tenant_record"),
		// 哈希链：按车场+序号顺序读取
		index.Fields("tenant_id", "lot_id", "sequence").Unique().StorageKey("idx_billing_audit_chain"),
		// 按车牌+时间查询
		index.Fields("tenant_id", "plate_number", "created_at").StorageKey("idx_billing_audit_plate_time"),
		// 按车场+时间查询
		index.Fields("tenant_id", "lot_id", "created_at").StorageKey("idx_billing_audit_lot_time"),
	}
}
