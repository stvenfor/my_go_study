//go:build integration

package mall

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
	"model/entity"
)

// TestAftersalesCancelRestoresStockAndCodes 已付未履约取消：实物回补 + 兑换码回收 + 余额退款。
func TestAftersalesCancelRestoresStockAndCodes(t *testing.T) {
	db := openMoneyDB(t)
	ctx := context.Background()
	svc := newMoneyService(db)
	uid := "ma1-cancel"
	if err := db.WithContext(ctx).Create(&entity.WysCashWallet{UserID: uid, BalanceFen: 500, UpdatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mustCreate(t, db, &entity.WysMallProduct{ProductID: 801, StoreID: 1, Kind: entity.MallKindPhysical, Title: "p", Status: entity.MallProductOnShelf})
	mustCreate(t, db, &entity.WysMallProduct{ProductID: 802, StoreID: 1, Kind: entity.MallKindVirtual, Title: "v", Status: entity.MallProductOnShelf})
	mustCreate(t, db, &entity.WysMallSKU{SKUID: 8011, ProductID: 801, Title: "s", Price: "3.00", StockQty: 5, Status: entity.MallSKUOn})
	dt := entity.MallDeliverRedeemCode
	mustCreate(t, db, &entity.WysMallSKU{SKUID: 8021, ProductID: 802, Title: "v", Price: "2.00", Status: entity.MallSKUOn, DeliverType: &dt})
	ch := entity.MallPayBalance
	mustCreate(t, db, &entity.WysMallOrder{
		OrderID: 8801, OrderNo: "IT8801", StoreID: 1, BuyerUserID: uid, IdempotencyKey: "it8801",
		Status: entity.MallOrderPaid, PaymentChannel: &ch, Amount: "5.00", CreatedAt: now, UpdatedAt: now, PaidAt: &now,
	})
	mustCreate(t, db, &entity.WysMallOrderItem{
		ItemID: 88011, OrderID: 8801, SKUID: 8011, ProductID: 801, Kind: entity.MallKindPhysical,
		ProductTitle: "s", Price: "3.00", Qty: 1, LineAmount: "3.00", CreatedAt: now,
	})
	mustCreate(t, db, &entity.WysMallOrderItem{
		ItemID: 88012, OrderID: 8801, SKUID: 8021, ProductID: 802, Kind: entity.MallKindVirtual,
		ProductTitle: "v", Price: "2.00", Qty: 1, LineAmount: "2.00", CreatedAt: now,
	})
	itemID := int64(88012)
	mustCreate(t, db, &entity.WysMallVirtualCode{SKUID: 8021, Code: "CODE-1", Status: entity.MallCodeIssued, OrderItemID: &itemID})
	mustCreate(t, db, &entity.WysMallPayment{
		PaymentID: 880101, PaymentNo: "P880101", OrderID: 8801, UserID: uid,
		PaymentChannel: entity.MallPayBalance, Amount: "5.00", RefundedAmount: "0.00",
		Status: entity.MallPaymentSuccess, PaidAt: &now,
	})

	if _, err := svc.CancelOrder(ctx, uid, 8801); err != nil {
		t.Fatal(err)
	}
	var sku entity.WysMallSKU
	if err := db.Where("sku_id = ?", 8011).First(&sku).Error; err != nil {
		t.Fatal(err)
	}
	if sku.StockQty != 6 {
		t.Fatalf("库存 %d，应回补到 6", sku.StockQty)
	}
	var code entity.WysMallVirtualCode
	if err := db.Where("code = ?", "CODE-1").First(&code).Error; err != nil {
		t.Fatal(err)
	}
	if code.Status != entity.MallCodeUnused || code.OrderItemID != nil {
		t.Fatalf("兑换码未回收：status=%d item=%v", code.Status, code.OrderItemID)
	}
	if got := cashFen(t, db, uid); got != 1000 {
		t.Fatalf("余额 %d，应退回 1000", got)
	}
	var pay entity.WysMallPayment
	if err := db.Where("payment_id = ?", 880101).First(&pay).Error; err != nil {
		t.Fatal(err)
	}
	if pay.RefundedAmount != "5.00" {
		t.Fatalf("已退金额 %s，应为 5.00", pay.RefundedAmount)
	}
	var refunds int64
	if err := db.Model(&entity.WysMallRefund{}).Where("order_id = ?", 8801).Count(&refunds).Error; err != nil {
		t.Fatal(err)
	}
	if refunds != 1 {
		t.Fatalf("退款单 %d 条，应为 1（余额腿）", refunds)
	}
}

// TestAftersalesReturnCompleteRefundsAndRestocks 退货收货：回补库存 + 累加已退量 + 关单 + 退款。
func TestAftersalesReturnCompleteRefundsAndRestocks(t *testing.T) {
	db := openMoneyDB(t)
	ctx := context.Background()
	svc := newMoneyService(db)
	uid := "ma4-return"
	if err := db.WithContext(ctx).Create(&entity.WysCashWallet{UserID: uid, BalanceFen: 700, UpdatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mustCreate(t, db, &entity.WysMallProduct{ProductID: 901, StoreID: 1, Kind: entity.MallKindPhysical, Title: "p", Status: entity.MallProductOnShelf})
	mustCreate(t, db, &entity.WysMallSKU{SKUID: 9011, ProductID: 901, Title: "s", Price: "3.00", StockQty: 1, Status: entity.MallSKUOn})
	ch := entity.MallPayBalance
	mustCreate(t, db, &entity.WysMallOrder{
		OrderID: 9901, OrderNo: "IT9901", StoreID: 1, BuyerUserID: uid, IdempotencyKey: "it9901",
		Status: entity.MallOrderFulfilled, PaymentChannel: &ch, Amount: "3.00", CreatedAt: now, UpdatedAt: now, PaidAt: &now,
	})
	mustCreate(t, db, &entity.WysMallOrderItem{
		ItemID: 99011, OrderID: 9901, SKUID: 9011, ProductID: 901, Kind: entity.MallKindPhysical,
		ProductTitle: "s", Price: "3.00", Qty: 1, LineAmount: "3.00", CreatedAt: now,
	})
	mustCreate(t, db, &entity.WysMallPayment{
		PaymentID: 990101, PaymentNo: "P990101", OrderID: 9901, UserID: uid,
		PaymentChannel: entity.MallPayBalance, Amount: "3.00", RefundedAmount: "0.00",
		Status: entity.MallPaymentSuccess, PaidAt: &now,
	})
	mustCreate(t, db, &entity.WysMallReturnPolicy{StoreID: 1, CategoryID: 0, Returnable: 1, WindowDays: 7, RestockOnRefund: 1})
	ret := &entity.WysMallReturn{
		ReturnNo: "R9901", OrderID: 9901, StoreID: 1, BuyerUserID: uid,
		Type: entity.MallReturnTypeReturn, Status: entity.MallReturnReceived,
		RefundAmount: "3.00", RefundPoints: 0, CreatedAt: now, UpdatedAt: now,
	}
	mustCreate(t, db, ret)
	mustCreate(t, db, &entity.WysMallReturnItem{
		ReturnID: ret.ReturnID, OrderItemID: 99011, SKUID: 9011, ProductID: 901,
		Kind: entity.MallKindPhysical, Qty: 1, RefundAmount: "3.00", CreatedAt: now,
	})

	err := svc.repo.WithTx(ctx, func(ctx context.Context) error {
		return svc.completeReturnLocked(ctx, ret, "staff", "test", entity.MallReturnReceived)
	})
	if err != nil {
		t.Fatal(err)
	}
	var sku entity.WysMallSKU
	if err := db.Where("sku_id = ?", 9011).First(&sku).Error; err != nil {
		t.Fatal(err)
	}
	if sku.StockQty != 2 {
		t.Fatalf("库存 %d，应回补到 2", sku.StockQty)
	}
	var item entity.WysMallOrderItem
	if err := db.Where("item_id = ?", 99011).First(&item).Error; err != nil {
		t.Fatal(err)
	}
	if item.ReturnedQty != 1 {
		t.Fatalf("已退量 %d，应为 1", item.ReturnedQty)
	}
	if got := orderStatus(t, db, 9901); got != entity.MallOrderClosed {
		t.Fatalf("订单状态 %d，应关单", got)
	}
	if got := cashFen(t, db, uid); got != 1000 {
		t.Fatalf("余额 %d，应退回 1000", got)
	}
	var retNow entity.WysMallReturn
	if err := db.Where("return_id = ?", ret.ReturnID).First(&retNow).Error; err != nil {
		t.Fatal(err)
	}
	if retNow.Status != entity.MallReturnCompleted {
		t.Fatalf("退货单状态 %d，应完成", retNow.Status)
	}
}

func mustCreate(t *testing.T, db *gorm.DB, v any) {
	t.Helper()
	if err := db.Create(v).Error; err != nil {
		t.Fatal(err)
	}
}

// TestAftersalesConcurrentCancelRestoresOnce 5 路并发取消：库存/退款只落一次。
func TestAftersalesConcurrentCancelRestoresOnce(t *testing.T) {
	db := openMoneyDB(t)
	ctx := context.Background()
	svc := newMoneyService(db)
	uid := "ma1-concurrent"
	if err := db.WithContext(ctx).Create(&entity.WysCashWallet{UserID: uid, BalanceFen: 500, UpdatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mustCreate(t, db, &entity.WysMallProduct{ProductID: 811, StoreID: 1, Kind: entity.MallKindPhysical, Title: "p", Status: entity.MallProductOnShelf})
	mustCreate(t, db, &entity.WysMallSKU{SKUID: 8111, ProductID: 811, Title: "s", Price: "1.50", StockQty: 5, Status: entity.MallSKUOn})
	ch := entity.MallPayBalance
	mustCreate(t, db, &entity.WysMallOrder{
		OrderID: 8811, OrderNo: "IT8811", StoreID: 1, BuyerUserID: uid, IdempotencyKey: "it8811",
		Status: entity.MallOrderPaid, PaymentChannel: &ch, Amount: "3.00", CreatedAt: now, UpdatedAt: now, PaidAt: &now,
	})
	mustCreate(t, db, &entity.WysMallOrderItem{
		ItemID: 88111, OrderID: 8811, SKUID: 8111, ProductID: 811, Kind: entity.MallKindPhysical,
		ProductTitle: "s", Price: "1.50", Qty: 2, LineAmount: "3.00", CreatedAt: now,
	})
	mustCreate(t, db, &entity.WysMallPayment{
		PaymentID: 881101, PaymentNo: "P881101", OrderID: 8811, UserID: uid,
		PaymentChannel: entity.MallPayBalance, Amount: "3.00", RefundedAmount: "0.00",
		Status: entity.MallPaymentSuccess, PaidAt: &now,
	})

	done := make(chan error, 5)
	for i := 0; i < 5; i++ {
		go func() {
			_, err := svc.CancelOrder(ctx, uid, 8811)
			done <- err
		}()
	}
	for i := 0; i < 5; i++ {
		if err := <-done; err != nil && !errors.Is(err, ErrOrderNotCancelable) && !errors.Is(err, ErrOrderAlreadySettled) {
			t.Fatalf("并发取消意外错误: %v", err)
		}
	}
	var sku entity.WysMallSKU
	if err := db.Where("sku_id = ?", 8111).First(&sku).Error; err != nil {
		t.Fatal(err)
	}
	if sku.StockQty != 7 {
		t.Fatalf("库存 %d，应只回补一次到 7", sku.StockQty)
	}
	if got := cashFen(t, db, uid); got != 800 {
		t.Fatalf("余额 %d，应只退一次到 800", got)
	}
	var refunds int64
	if err := db.Model(&entity.WysMallRefund{}).Where("order_id = ?", 8811).Count(&refunds).Error; err != nil {
		t.Fatal(err)
	}
	if refunds != 1 {
		t.Fatalf("退款单 %d 条，应为 1", refunds)
	}
	var delta int64
	if err := db.Model(&entity.WysMallStockLog{}).Where("ref_type = ? AND ref_id = ?", "order", "IT8811").Select("COALESCE(SUM(delta),0)").Scan(&delta).Error; err != nil {
		t.Fatal(err)
	}
	if delta != 2 {
		t.Fatalf("库存流水 Σdelta=%d，应为 +2", delta)
	}
}
