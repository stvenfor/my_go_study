// service_payment.go 支付用例：本地余额结算、渠道下单、回调核销。
//
// 口径：支付成功与订单状态变更必须同事务；渠道回调走 payment 域验签后回流本文件。
package mall

import (
	"app/internal/payment"
	"app/internal/points"
	"app/internal/wallet"
	"context"
	"errors"
	"fmt"
	"model/entity"
	"strconv"
	"strings"
	"time"
)

// PayOrder 支付入口。
//
// 微信 / 支付宝是「客户端在 App 里付款」，本地无权判定成功：改走 StartChannelPay
// 落 pending 流水，等渠道回调（或查单）核销后由 SettleChannelPaid 推进订单，
// 消除 P0-2 之前「调用即已付、无流水」的假成功。
// 余额 / 积分 / IAP 占位渠道仍走 settleLocal。
func (u *Service) PayOrder(ctx context.Context, buyerUserID string, orderID int64, channel int16) (*MallPayResult, error) {
	if !entity.ValidMallPaymentChannel(channel) {
		return nil, ErrInvalidChannel
	}
	if channel == entity.MallPayWeChat || channel == entity.MallPayAlipay {
		return u.StartChannelPay(ctx, buyerUserID, orderID, channel)
	}
	detail, err := u.settleLocal(ctx, buyerUserID, orderID, channel)
	if err != nil {
		return nil, err
	}
	return &MallPayResult{Status: "paid", Detail: detail}, nil
}

// MallPayResult 支付返回：本地结单给订单详情；渠道支付给唤起参数与 out_trade_no。
// MallPayResult 支付返回：本地结单给订单详情；渠道支付给唤起参数与 out_trade_no。
type MallPayResult struct {
	Status        string                  `json:"status"` // paid | pending
	Detail        *entity.MallOrderDetail `json:"detail,omitempty"`
	OutTradeNo    string                  `json:"out_trade_no,omitempty"`
	PrepayChannel string                  `json:"prepay_channel,omitempty"`
	PrepayParams  map[string]any          `json:"prepay_params,omitempty"`
}

// StartChannelPay 落一条 pending 渠道流水并取回 SDK 唤起参数（不改订单状态）。
// StartChannelPay 落一条 pending 渠道流水并取回 SDK 唤起参数（不改订单状态）。
func (u *Service) StartChannelPay(ctx context.Context, buyerUserID string, orderID int64, channel int16) (*MallPayResult, error) {
	if u.pay == nil {
		return nil, ErrPayGatewayUnavailable
	}
	order, err := u.repo.GetOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	switch order.Status {
	case entity.MallOrderPaid, entity.MallOrderFulfilled:
		return nil, ErrOrderAlreadySettled
	case entity.MallOrderUnpaid:
	default:
		return nil, ErrOrderNotPayable
	}
	if entity.MallOrderPayExpired(order.Status, order.CreatedAt, time.Now()) {
		return nil, ErrOrderPayExpired
	}
	if entity.IsZeroMoney(order.Amount) {
		return nil, ErrNeedCNYChannel
	}
	fen, err := entity.ParseYuanToFen(order.Amount)
	if err != nil || fen <= 0 {
		return nil, ErrInvalidPrice
	}
	channelName, err := mallPayChannelName(channel)
	if err != nil {
		return nil, err
	}
	prepay, err := u.pay.Prepay(ctx, payment.PrepayInput{
		Channel:   channelName,
		AmountFen: fen,
		Subject:   mallPaySubject(order.OrderNo),
		UserID:    buyerUserID,
		RefType:   entity.PaymentRefMallOrder,
		RefID:     strconv.FormatInt(orderID, 10),
	})
	if err != nil {
		return nil, err
	}
	return &MallPayResult{
		Status:        "pending",
		OutTradeNo:    prepay.OutTradeNo,
		PrepayChannel: prepay.Channel,
		PrepayParams:  prepay.Params,
	}, nil
}

// SettleChannelPaid 实现 payment.Settler：渠道核销后把商城单推进到已支付。
//
// 与 payment.settleByFact 同处一个事务：这里失败会连流水一起回滚，
// 不会出现「流水 paid、订单 unpaid」。混合单（积分 + 人民币）的积分在这一步才扣，
// 渠道未收款成功就不能动积分账。
// SettleChannelPaid 实现 payment.Settler：渠道核销后把商城单推进到已支付。
//
// 与 payment.settleByFact 同处一个事务：这里失败会连流水一起回滚，
// 不会出现「流水 paid、订单 unpaid」。混合单（积分 + 人民币）的积分在这一步才扣，
// 渠道未收款成功就不能动积分账。
func (u *Service) SettleChannelPaid(ctx context.Context, refType, refID string, rec *entity.WysPaymentRecord) error {
	if refType != entity.PaymentRefMallOrder {
		return ErrNotFound
	}
	orderID, err := strconv.ParseInt(refID, 10, 64)
	if err != nil || orderID <= 0 {
		return ErrNotFound
	}
	channel, err := mallPayChannelByName(rec.Channel)
	if err != nil {
		return err
	}
	var locked *entity.WysMallOrder
	err = u.repo.WithTx(ctx, func(ctx context.Context) error {
		var err error
		locked, err = u.repo.LockOrderForSettle(ctx, orderID, rec.UserID)
		if err != nil {
			return err
		}
		if locked.Status == entity.MallOrderPaid || locked.Status == entity.MallOrderFulfilled {
			return nil
		}
		if locked.Status != entity.MallOrderUnpaid {
			return ErrOrderNotPayable
		}
		if locked.TotalPoints > 0 {
			if u.pointsSvc == nil {
				return points.ErrPointsInsufficient
			}
			if _, err := u.pointsSvc.Debit(ctx, rec.UserID, locked.TotalPoints,
				entity.PointsReasonMallPay, refID); err != nil {
				return err
			}
		}
		_, err = u.repo.PayOrderLocal(ctx, orderID, rec.UserID, channel, rec.OutTradeNo, !u.remoteStock)
		return err
	})
	if err != nil {
		return err
	}
	// 事务提交后才确认远程库存：确认失败不能回滚资金核销（钱已经收了），
	// 由 order 进程的对账任务把 reserved → confirmed 补齐。
	u.confirmRemoteStock(locked)
	return nil
}

// mallPayChannelName 商城渠道编号 → payment 域渠道名。
// mallPayChannelName 商城渠道编号 → payment 域渠道名。
func mallPayChannelName(channel int16) (string, error) {
	switch channel {
	case entity.MallPayWeChat:
		return entity.PaymentChannelWeChat, nil
	case entity.MallPayAlipay:
		return entity.PaymentChannelAlipay, nil
	default:
		return "", ErrInvalidChannel
	}
}

// mallPayChannelByName payment 域渠道名 → 商城渠道编号。
// mallPayChannelByName payment 域渠道名 → 商城渠道编号。
func mallPayChannelByName(name string) (int16, error) {
	switch name {
	case entity.PaymentChannelWeChat:
		return entity.MallPayWeChat, nil
	case entity.PaymentChannelAlipay:
		return entity.MallPayAlipay, nil
	default:
		return 0, ErrInvalidChannel
	}
}

func mallPaySubject(orderNo string) string {
	if strings.TrimSpace(orderNo) == "" {
		return "商城订单"
	}
	return "商城订单-" + orderNo
}

// settleLocal 余额 / 积分 / IAP 占位渠道的本地结单（P0-3 的单事务形态）。
// settleLocal 余额 / 积分 / IAP 占位渠道的本地结单（P0-3 的单事务形态）。
func (u *Service) settleLocal(ctx context.Context, buyerUserID string, orderID int64, channel int16) (*entity.MallOrderDetail, error) {
	if !entity.ValidMallPaymentChannel(channel) {
		return nil, ErrInvalidChannel
	}
	order, err := u.repo.GetOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	if entity.MallOrderPayExpired(order.Status, order.CreatedAt, time.Now()) {
		if _, err := u.cancelUnpaidOrder(ctx, order.OrderID, buyerUserID); err != nil &&
			!errors.Is(err, ErrOrderNotCancelable) {
			return nil, err
		}
		return nil, ErrOrderPayExpired
	}
	// 口径②：混合单收「全额 order.Amount（现金）+ 全额 order.TotalPoints（积分）」就是正确写法。
	// 两笔价值来自不同字段、互不覆盖；不得改成「先算抵扣再收现金」—— 那会把积分抵扣价值
	// 重复用一次，形成二次打折 / 反向资损（少收 entity.PointsValueFen(TotalPoints)）。
	// entity.PointsValueFen 只用于派生展示原价，绝不进入本结算扣减。
	needsCNY := !entity.IsZeroMoney(order.Amount)
	needsPoints := order.TotalPoints > 0
	if needsCNY {
		if !entity.ValidMallCNYChannel(channel) {
			return nil, ErrNeedCNYChannel
		}
	} else if needsPoints {
		channel = entity.MallPayPoints
	}
	// ma-X2：IAP 收据校验未接，绝不允许「调用即标记已付」。等接入正式校验后放开。
	if channel == entity.MallPayAppleIAP || channel == entity.MallPayHuaweiIAP {
		return nil, ErrIAPPaymentUnsupported
	}

	ref := fmt.Sprintf("%d", orderID)
	var detail *entity.MallOrderDetail
	// 扣积分 + 扣钱包 + 改单/履约在同一事务里完成：任一步失败整体回滚，
	// 不再有「补偿也可能失败还被吞掉」的 restorePayDebits 分支。
	err = u.repo.WithTx(ctx, func(ctx context.Context) error {
		// 资金动作前必须先锁订单行：
		// 1) 并发两笔支付若先扣款后锁单，会各扣一次、只有一单生效；
		// 2) 对已支付订单重复支付时，旧实现会再扣一次款然后幂等返回 —— 现在跳过扣减。
		locked, err := u.repo.LockOrderForSettle(ctx, orderID, buyerUserID)
		if err != nil {
			return err
		}
		alreadySettled := locked.Status == entity.MallOrderPaid || locked.Status == entity.MallOrderFulfilled
		if needsPoints && !alreadySettled {
			if u.pointsSvc == nil {
				return points.ErrPointsInsufficient
			}
			if _, err := u.pointsSvc.Debit(ctx, buyerUserID, order.TotalPoints, entity.PointsReasonMallPay, ref); err != nil {
				return err
			}
		}
		if needsCNY && channel == entity.MallPayBalance && !alreadySettled {
			if u.walletSvc == nil {
				return wallet.ErrCashInsufficient
			}
			fen, err := entity.ParseYuanToFen(order.Amount)
			if err != nil || fen <= 0 {
				return ErrInvalidPrice
			}
			if _, err := u.walletSvc.Debit(ctx, buyerUserID, fen, entity.CashReasonMallPay, ref); err != nil {
				return err
			}
		}
		d, err := u.repo.PayOrderLocal(ctx, orderID, buyerUserID, channel, "", !u.remoteStock)
		if err != nil {
			return err
		}
		detail = d
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 余额/积分/IAP 本地结单同样要确认远程库存（full 模式）；失败交给对账兜底。
	u.confirmRemoteStock(order)
	return detail, nil
}

// CancelOrder 取消未支付订单；已支付未履约则取消并按 ADR-0015 将人民币退回钱包、积分退回积分账。
