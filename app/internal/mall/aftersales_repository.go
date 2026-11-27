// aftersales_repository.go 商城逆向链路的仓储端口。
//
// 单独成一个接口而不是塞进 Repository：既有的测试替身（payOrderRepo 等）
// 只关心正向支付链路，不该为了售后被迫实现十几个空方法。Service 在构造时
// 做一次类型断言，真实 Postgres 仓储全都实现，替身没实现时售后能力直接不可用。
package mall

import (
	"context"
	"errors"

	"model/entity"
)

var (
	ErrReturnNotAllowed      = errors.New("该订单当前不可申请售后")
	ErrReturnStateInvalid    = errors.New("退货单状态不允许该操作")
	ErrReturnActiveExists    = errors.New("该订单已有进行中的售后单")
	ErrReturnQtyExceeded     = errors.New("退货数量超过可退数量")
	ErrReturnTypeInvalid     = errors.New("退货类型与商品不符")
	ErrShipmentStateInvalid  = errors.New("发货单状态不允许该操作")
	ErrShipmentQtyExceeded   = errors.New("发货数量超过未发数量")
	ErrShipmentNoLines       = errors.New("发货单至少需要一行实体商品")
	ErrTrackingIncomplete    = errors.New("承运商与运单号必须同时填写")
	ErrCodeNotRecoverable    = errors.New("兑换码已不可回收，取消会回滚")
	ErrAftersalesUnavailable = errors.New("售后仓储未装配")
	ErrIAPRefundUnsupported  = errors.New("内购渠道暂不支持退款")
	ErrIAPPaymentUnsupported = errors.New("内购渠道暂未接入，禁止假成功")
)

// AftersalesRepository 售后、发货、政策、退款与后台管理。
type AftersalesRepository interface {
	// 退货政策：子类目 → 父类目 → 门店兜底 → nil。
	ResolveReturnPolicy(ctx context.Context, storeID int, categoryID *int64) (*entity.WysMallReturnPolicy, error)
	UpsertReturnPolicy(ctx context.Context, p *entity.WysMallReturnPolicy) error
	ListReturnPolicies(ctx context.Context, storeID int) ([]entity.WysMallReturnPolicy, error)

	// 发货单
	CreateShipment(ctx context.Context, sh *entity.WysMallShipment) error
	GetShipment(ctx context.Context, shipmentID int64) (*entity.WysMallShipment, error)
	ListShipmentsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallShipment, error)
	MarkShipmentReceived(ctx context.Context, shipmentID int64, storeID int) (*entity.WysMallShipment, error)

	// 退货单
	CreateReturn(ctx context.Context, ret *entity.WysMallReturn, items []entity.WysMallReturnItem) error
	GetReturn(ctx context.Context, returnID int64) (*entity.WysMallReturn, error)
	LockReturn(ctx context.Context, returnID int64) (*entity.WysMallReturn, error)
	ListReturnsByBuyer(ctx context.Context, buyerUserID string, statuses []int16, offset, limit int) ([]entity.WysMallReturn, int64, error)
	ListReturnsByStore(ctx context.Context, storeID int, statuses []int16, offset, limit int) ([]entity.WysMallReturn, int64, error)
	ListReturnItems(ctx context.Context, returnID int64) ([]entity.WysMallReturnItem, error)
	ListReturnItemsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallReturnItem, error)
	ListReturnsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallReturn, error)
	GetProductCategory(ctx context.Context, productID int64) (*int64, error)
	GetCategory(ctx context.Context, categoryID int64) (*entity.WysMallCategory, error)
	ListActiveReturnsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallReturn, error)
	SetReturnStatus(ctx context.Context, returnID int64, from, to int16, actor, note string, patch map[string]interface{}) error
	AddReturnLog(ctx context.Context, returnID int64, from *int16, to int16, actor, note string) error

	// 退款：幂等建单 + 支付单累计已退。
	CreateRefundIfAbsent(ctx context.Context, r *entity.WysMallRefund) (bool, error)
	ListRefundsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallRefund, error)
	ListRefundsByReturn(ctx context.Context, returnID int64) ([]entity.WysMallRefund, error)
	AddPaymentRefunded(ctx context.Context, paymentID int64, amountFen int64) error

	// 商家订单与后台商品管理。
	ListOrdersByStore(ctx context.Context, storeID int, statuses []int16, offset, limit int) ([]entity.WysMallOrder, int64, error)
	ListProductsByStore(ctx context.Context, storeID int, offset, limit int) ([]entity.WysMallProduct, int64, error)
	ListAllSKUsByProduct(ctx context.Context, productID int64) ([]entity.WysMallSKU, error)
	UpdateProduct(ctx context.Context, productID int64, patch map[string]interface{}) error
	SoftDeleteProduct(ctx context.Context, productID int64) error
	UpdateSKU(ctx context.Context, skuID int64, patch map[string]interface{}) error
	SoftDeleteSKU(ctx context.Context, skuID int64) error
	AddStockLog(ctx context.Context, log *entity.WysMallStockLog) error
	AddOrderItemReturnedQty(ctx context.Context, itemID int64, qty int) error
	RestockSKU(ctx context.Context, skuID int64, qty int) (before, after int, err error)
	CloseOrderIfFullyReturned(ctx context.Context, orderID int64, actor string) (bool, error)
}
