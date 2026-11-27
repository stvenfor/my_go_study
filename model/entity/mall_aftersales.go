// mall_aftersales.go 商城逆向链路：发货、退货、退款、政策与库存流水。
package entity

import (
	"encoding/json"
	"time"
)

const (
	// 发货单状态：0 待发货 1 已发货 2 已签收 3 已作废。
	MallShipmentPending   int16 = 0
	MallShipmentShipped   int16 = 1
	MallShipmentReceived  int16 = 2
	MallShipmentCancelled int16 = 3

	// 退货单类型：1 仅退款 2 退货退款。
	MallReturnTypeRefundOnly int16 = 1
	MallReturnTypeReturn     int16 = 2

	// 退货单状态机：0 待审核 1 已同意 2 已驳回 3 买家已寄回 4 商家已收货 5 已完成 6 已撤销。
	MallReturnPending     int16 = 0
	MallReturnApproved    int16 = 1
	MallReturnRejected    int16 = 2
	MallReturnShippedBack int16 = 3
	MallReturnReceived    int16 = 4
	MallReturnCompleted   int16 = 5
	MallReturnCancelled   int16 = 6

	// 退款单状态：0 处理中 1 成功 2 失败。
	MallRefundPending int16 = 0
	MallRefundSuccess int16 = 1
	MallRefundFailed  int16 = 2

	// 库存流水业务类型：负数=扣减，正数=回补。
	MallStockOutOrder    int16 = 1 // 下单占用（支付成功时扣）
	MallStockInCancel    int16 = 2 // 取消回补
	MallStockInReturn    int16 = 3 // 退货入库
	MallStockAdjustAdmin int16 = 4 // 后台调整
	MallStockOutRollback int16 = 5 // 锁定库存释放（超时关单）

	// 退款渠道与原支付渠道同义；5=积分 6=余额。
	MallRefundChannelPoints  int16 = MallPayPoints
	MallRefundChannelBalance int16 = MallPayBalance

	PermMallAftersalesWrite = "mall.aftersales.write"

	// MallReturnDefaultWindowDays 无政策命中时的兜底判定：不可退。
	// 这里刻意不给"默认 7 天"，缺数据一律判不合格（见 docs/mall-aftersales.md）。
	MallReturnPolicyFallbackNone int16 = 0
)

const (
	WysMallShipmentTable     = "wys_mall_shipment"
	WysMallReturnTable       = "wys_mall_return"
	WysMallReturnItemTable   = "wys_mall_return_item"
	WysMallReturnLogTable    = "wys_mall_return_log"
	WysMallReturnPolicyTable = "wys_mall_return_policy"
	WysMallStockLogTable     = "wys_mall_stock_log"
)

// MallShipmentStatusText 后台展示文案。
func MallShipmentStatusText(s int16) string {
	switch s {
	case MallShipmentPending:
		return "待发货"
	case MallShipmentShipped:
		return "已发货"
	case MallShipmentReceived:
		return "已签收"
	case MallShipmentCancelled:
		return "已作废"
	default:
		return "未知"
	}
}

// MallReturnStatusText 后台展示文案。
func MallReturnStatusText(s int16) string {
	switch s {
	case MallReturnPending:
		return "待审核"
	case MallReturnApproved:
		return "已同意"
	case MallReturnRejected:
		return "已驳回"
	case MallReturnShippedBack:
		return "买家已寄回"
	case MallReturnReceived:
		return "商家已收货"
	case MallReturnCompleted:
		return "已完成"
	case MallReturnCancelled:
		return "已撤销"
	default:
		return "未知"
	}
}

// MallReturnTerminal 终态：已完成 / 已驳回 / 已撤销。
func MallReturnTerminal(s int16) bool {
	return s == MallReturnCompleted || s == MallReturnRejected || s == MallReturnCancelled
}

// WysMallShipment 发货单。一单可拆多包裹，故与订单一对多。
type WysMallShipment struct {
	ShipmentID     int64           `json:"shipment_id" gorm:"primaryKey"`
	OrderID        int64           `json:"order_id"`
	StoreID        int             `json:"store_id"`
	Status         int16           `json:"status"`
	Carrier        string          `json:"carrier" gorm:"size:64"`
	TrackingNo     string          `json:"tracking_no" gorm:"size:64"`
	ShippedAt      *time.Time      `json:"shipped_at,omitempty"`
	ReceivedAt     *time.Time      `json:"received_at,omitempty"`
	Items          json.RawMessage `json:"items" gorm:"type:jsonb;column:items_snapshot"`
	OperatorUserID string          `json:"operator_user_id" gorm:"size:64"`
	Remark         string          `json:"remark"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
	DeletedAt      *time.Time      `json:"deleted_at,omitempty"`
}

func (WysMallShipment) TableName() string { return WysMallShipmentTable }

// ShipmentLine 发货包裹内的行快照（sku + 数量）。
type ShipmentLine struct {
	OrderItemID  int64  `json:"order_item_id"`
	SKUID        int64  `json:"sku_id"`
	ProductTitle string `json:"product_title"`
	Qty          int    `json:"qty"`
}

// WysMallReturn 退货/退款申请主单。
type WysMallReturn struct {
	ReturnID    int64           `json:"return_id" gorm:"primaryKey"`
	ReturnNo    string          `json:"return_no"`
	OrderID     int64           `json:"order_id"`
	StoreID     int             `json:"store_id"`
	BuyerUserID string          `json:"buyer_user_id" gorm:"size:64"`
	Type        int16           `json:"type"`
	Status      int16           `json:"status"`
	ReasonCode  string          `json:"reason_code" gorm:"size:64"`
	ReasonText  string          `json:"reason_text"`
	Evidence    json.RawMessage `json:"evidence,omitempty" gorm:"type:jsonb"`

	// 应退金额在审核时锁定，避免后续改价影响退款额。
	RefundAmount string `json:"refund_amount" gorm:"type:numeric(10,2)"`
	RefundPoints int64  `json:"refund_points"`

	// 退货物流（买家寄回）
	ReturnCarrier    string     `json:"return_carrier,omitempty" gorm:"size:64"`
	ReturnTrackingNo string     `json:"return_tracking_no,omitempty" gorm:"size:64"`
	ReturnedAt       *time.Time `json:"returned_at,omitempty"`

	// 审核
	ReviewerUserID string     `json:"reviewer_user_id,omitempty" gorm:"size:64"`
	ReviewedAt     *time.Time `json:"reviewed_at,omitempty"`
	RejectReason   string     `json:"reject_reason"`

	CompletedAt *time.Time `json:"completed_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	DeletedAt   *time.Time `json:"deleted_at,omitempty"`
}

func (WysMallReturn) TableName() string { return WysMallReturnTable }

// WysMallReturnItem 退货行；数量与退款额按 order_item 快照拆分。
type WysMallReturnItem struct {
	ReturnItemID int64     `json:"return_item_id" gorm:"primaryKey"`
	ReturnID     int64     `json:"return_id"`
	OrderItemID  int64     `json:"order_item_id"`
	SKUID        int64     `json:"sku_id" gorm:"column:sku_id"`
	ProductID    int64     `json:"product_id"`
	Kind         int16     `json:"kind"`
	Qty          int       `json:"qty"`
	RefundAmount string    `json:"refund_amount" gorm:"type:numeric(10,2)"`
	RefundPoints int64     `json:"refund_points"`
	CreatedAt    time.Time `json:"created_at"`
}

func (WysMallReturnItem) TableName() string { return WysMallReturnItemTable }

// WysMallReturnLog 退货状态变更日志，只追加。
type WysMallReturnLog struct {
	LogID       int64     `json:"log_id" gorm:"primaryKey"`
	ReturnID    int64     `json:"return_id"`
	FromStatus  *int16    `json:"from_status,omitempty"`
	ToStatus    int16     `json:"to_status"`
	ActorUserID string    `json:"actor_user_id" gorm:"size:64"`
	Note        string    `json:"note"`
	CreatedAt   time.Time `json:"created_at"`
}

func (WysMallReturnLog) TableName() string { return WysMallReturnLogTable }

// WysMallReturnPolicy 退货政策。category_id=0 表示门店级兜底行。
// 解析顺序：子类目 → 父类目 → 门店兜底 → 不可退。
type WysMallReturnPolicy struct {
	PolicyID   int64 `json:"policy_id" gorm:"primaryKey"`
	StoreID    int   `json:"store_id"`
	CategoryID int64 `json:"category_id"`
	Returnable int16 `json:"returnable"`
	// WindowDays 签收后可申请退货的天数；Returnable=0 时无意义。
	WindowDays int `json:"window_days"`
	// RestockOnRefund 退货入库后是否回补库存（生鲜/开封类可设 0）。
	RestockOnRefund int16      `json:"restock_on_refund"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	DeletedAt       *time.Time `json:"deleted_at,omitempty"`
}

func (WysMallReturnPolicy) TableName() string { return WysMallReturnPolicyTable }

// WysMallStockLog 库存流水。库存只在 SKU 行上，回补/扣减必须留痕。
type WysMallStockLog struct {
	LogID     int64 `json:"log_id" gorm:"primaryKey"`
	SKUID     int64 `json:"sku_id" gorm:"column:sku_id"`
	ProductID int64 `json:"product_id"`
	StoreID   int   `json:"store_id"`
	BizType   int16 `json:"biz_type"`
	// RefType/RefNo 指向订单或退货单，用于幂等与对账。
	RefType        string    `json:"ref_type" gorm:"size:32"`
	RefID          string    `json:"ref_id" gorm:"size:64"`
	Delta          int       `json:"delta"`
	BeforeQty      int       `json:"before_qty"`
	AfterQty       int       `json:"after_qty"`
	OperatorUserID string    `json:"operator_user_id" gorm:"size:64"`
	CreatedAt      time.Time `json:"created_at"`
}

func (WysMallStockLog) TableName() string { return WysMallStockLogTable }

// WysMallRefund 退款单。原表在 mall_schema.sql 已存在但无 Go 实体，随本片补上。
// 一单可拆多腿（人民币腿 + 积分腿），故幂等键在 (refund_no) 与 (channel, out_refund_no) 两层。
type WysMallRefund struct {
	RefundID        int64           `json:"refund_id" gorm:"primaryKey"`
	RefundNo        string          `json:"refund_no"`
	PaymentID       int64           `json:"payment_id"`
	OrderID         int64           `json:"order_id"`
	ReturnID        int64           `json:"return_id"`
	UserID          string          `json:"user_id" gorm:"size:64"`
	PaymentChannel  int16           `json:"payment_channel"`
	Amount          string          `json:"amount" gorm:"type:numeric(10,2)"`
	Points          int64           `json:"points"`
	Status          int16           `json:"status"`
	OutRefundNo     string          `json:"out_refund_no"`
	ChannelRefundNo string          `json:"channel_refund_no,omitempty"`
	ChannelPayload  json.RawMessage `json:"channel_payload,omitempty" gorm:"type:jsonb"`
	Reason          string          `json:"reason"`
	OperatorUserID  string          `json:"operator_user_id" gorm:"size:64"`
	SucceededAt     *time.Time      `json:"succeeded_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

func (WysMallRefund) TableName() string { return WysMallRefundTable }
