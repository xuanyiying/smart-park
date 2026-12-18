package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"github.com/google/uuid"
)

// BillingAppealTicket is a billing dispute ticket. Unlike audit logs (strictly
// append-only), a ticket's status/handler/resolution evolve through its
// lifecycle, but the frozen evidence package (package_json/package_hash) is
// immutable once created.
type BillingAppealTicket struct {
	ent.Schema
}

func (BillingAppealTicket) Fields() []ent.Field {
	return []ent.Field{
		field.UUID("id", uuid.UUID{}).
			Default(uuid.New).
			Immutable().
			StorageKey("id"),
		field.UUID("tenant_id", uuid.UUID{}).
			Immutable().
			Comment("租户ID"),
		field.String("ticket_no").
			MaxLen(32).
			NotEmpty().
			Immutable().
			Comment("工单号 AP-YYYYMMDD-XXXX"),
		field.UUID("lot_id", uuid.UUID{}).
			Immutable().
			Comment("停车场ID"),
		field.String("record_id").
			MaxLen(128).
			NotEmpty().
			Immutable().
			Comment("关联计费记录ID"),
		field.String("plate_number").
			MaxLen(32).
			Immutable().
			Comment("车牌号"),
		field.String("status").
			MaxLen(16).
			NotEmpty().
			Default("PENDING").
			Comment("工单状态 PENDING/IN_REVIEW/RESOLVED/REJECTED"),
		field.Text("reason").
			Comment("申诉理由"),
		field.Text("package_json").
			Immutable().
			Comment("冻结证据包JSON（明细/快照/链校验/审计轨迹）"),
		field.String("package_hash").
			MaxLen(64).
			Immutable().
			Comment("证据包SHA-256封签"),
		field.String("handler").
			MaxLen(64).
			Default("").
			Comment("处理人"),
		field.Text("resolution").
			Default("").
			Comment("处理结论"),
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
		field.Time("updated_at").
			Default(time.Now).
			Comment("最后更新时间"),
		field.Time("resolved_at").
			Optional().
			Nillable().
			Comment("结单时间"),
	}
}

func (BillingAppealTicket) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tenant_id"),
		// 工单号在租户内唯一，按号查询走此索引
		index.Fields("tenant_id", "ticket_no").Unique().StorageKey("idx_appeal_tenant_ticketno"),
		// 按账单查工单
		index.Fields("tenant_id", "record_id").StorageKey("idx_appeal_tenant_record"),
		// 工单列表：状态 + 时间
		index.Fields("tenant_id", "status", "created_at").StorageKey("idx_appeal_tenant_status_time"),
		// 按车牌查询
		index.Fields("tenant_id", "plate_number", "created_at").StorageKey("idx_appeal_tenant_plate_time"),
	}
}
