// service.go 门店商城：目录、购物车、下单、本地模拟支付 —— 域内业务逻辑。
//
// 由 app/internal/usecase/mall_usecase.go 迁入。三处改动：
//  1. MallUsecase → Service（CreateXxx 入参类型本就没有域前缀，原名保留）；
//  2. 错误哨兵下沉 repository.go 并去掉 Mall 前缀（域内即命名空间），
//     原先指向 model/repository 的别名 var 块整块删除；
//  3. 跨域依赖收敛为 access / points / wallet 三个公开 Service。
package mall

import (
	"app/internal/access"
	"app/internal/catalog"
	"app/internal/payment"
	"app/internal/points"
	"app/internal/wallet"
	"context"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"math/big"
	"model/entity"
	"strings"
	"time"
)

// Service 商城用例。
type Service struct {
	repo      Repository
	after     AftersalesRepository
	accessSvc *access.Service
	pointsSvc *points.Service
	walletSvc *wallet.Service
	// pay 渠道支付网关（微信/支付宝）。为 nil 时渠道支付直接报错，
	// 不再保留「本地标记已付」的退路。
	pay *payment.Service
	// remoteCatalog 非 nil 时商品读路径走 gRPC（mall_split.mode != monolith）。
	remoteCatalog catalog.Service
	// remoteStock 为 true 时库存走 catalog 三段式（预留/确认/释放），
	// 本地仓储的 locked_qty / stock_qty 一律不动（mall_split.mode = full）。
	remoteStock bool
	// reserveTTL 远程库存预留有效期，与订单支付超时对齐。
	reserveTTL time.Duration
	// log 拆分模式下确认/释放失败只能记日志（对账兜底），故需要 logger。
	log *zap.Logger
}

// NewService 创建。points / wallet 可为 nil。
// 售后仓储通过类型断言装配：真实 Postgres 仓储全部实现，测试替身可只实现正向链路。
// NewService 创建。points / wallet 可为 nil。
// 售后仓储通过类型断言装配：真实 Postgres 仓储全部实现，测试替身可只实现正向链路。
func NewService(repo Repository, accessSvc *access.Service, pointsSvc *points.Service, walletSvc *wallet.Service) *Service {
	s := &Service{repo: repo, accessSvc: accessSvc, pointsSvc: pointsSvc, walletSvc: walletSvc, log: zap.NewNop()}
	if after, ok := repo.(AftersalesRepository); ok {
		s.after = after
	}
	return s
}

// WithLogger 注入日志（拆分模式下库存确认/释放失败必须留痕）。
// WithLogger 注入日志（拆分模式下库存确认/释放失败必须留痕）。
func (u *Service) WithLogger(l *zap.Logger) *Service {
	if u != nil && l != nil {
		u.log = l
	}
	return u
}

// WithPayment 注入 payment 域并把自己注册为该 ref_type 的核销器。
// WithPayment 注入 payment 域并把自己注册为该 ref_type 的核销器。
func (u *Service) WithPayment(pay *payment.Service) *Service {
	if pay == nil {
		return u
	}
	u.pay = pay
	pay.RegisterSettler(entity.PaymentRefMallOrder, u)
	return u
}

// CreateProduct 店员创建商品。
func (u *Service) requireCatalogWrite(ctx context.Context, actorID string, storeID int) error {
	sid := storeID
	if err := u.accessSvc.RequirePermission(ctx, actorID, entity.PermMallCatalogWrite, &sid); err != nil {
		if errors.Is(err, access.ErrForbidden) {
			return ErrForbidden
		}
		return err
	}
	return nil
}

// newMallOrderNo 生成对外可见的订单号（本地与 full 两条下单路径共用同一格式）。
// newMallOrderNo 生成对外可见的订单号（本地与 full 两条下单路径共用同一格式）。
func newMallOrderNo() string {
	return "O" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
}

func normalizeMoney(s string) (string, error) {
	s = strings.TrimSpace(s)
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		return "", fmt.Errorf("invalid money")
	}
	return formatMoney(r), nil
}

func formatMoney(r *big.Rat) string {
	return r.FloatString(2)
}
