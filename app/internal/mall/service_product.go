// service_product.go 商品域用例：商家建品 / 建 SKU / 加虚拟码，买家货架浏览。
//
// 拆自 service.go（2026-12）：Service 结构体与依赖不变，只按用例分文件。
package mall

import (
	"app/internal/access"
	"context"
	"encoding/json"
	"errors"
	"model/entity"
	"strings"
)

// CreateProduct 店员创建商品。
func (u *Service) CreateProduct(ctx context.Context, actorID string, storeID int, kind int16, title string, coverURL *string, status int16) (*entity.WysMallProduct, error) {
	if err := u.requireCatalogWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	if kind != entity.MallKindPhysical && kind != entity.MallKindVirtual {
		return nil, ErrInvalidKind
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, ErrInvalidTitle
	}
	if status != entity.MallProductDraft && status != entity.MallProductOnShelf && status != entity.MallProductOffShelf {
		status = entity.MallProductDraft
	}
	p := &entity.WysMallProduct{
		StoreID:     storeID,
		Kind:        kind,
		Title:       title,
		CoverURL:    coverURL,
		CoverAspect: 1.0,
		Status:      status,
	}
	if err := u.repo.CreateProduct(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// CreateSKUInput 创建 SKU 入参。
//
// 口径②（店员录入约定，见 docs/domains/mall-mixed-payment.md）：
//   - Price       = 抵扣后应付现金（元），不是原价；展示原价 = Price + entity.PointsValueFen(PricePoints)。
//   - PricePoints = 获得该抵扣所需的积分数量，不是「可抵扣金额」。
//
// 例：原价 10.40、用 50 积分抵 0.50 元 → 应录 Price="9.90"、PricePoints=50；
// 若把原价 10.40 填进 Price 又填 PricePoints=50，就变成现金按原价收、积分再扣一份价值的双重计费。
// 录入自校：entity.ParseYuanToFen(Price) + entity.PointsValueFen(PricePoints) == 期望原价分。
// CreateSKUInput 创建 SKU 入参。
//
// 口径②（店员录入约定，见 docs/domains/mall-mixed-payment.md）：
//   - Price       = 抵扣后应付现金（元），不是原价；展示原价 = Price + entity.PointsValueFen(PricePoints)。
//   - PricePoints = 获得该抵扣所需的积分数量，不是「可抵扣金额」。
//
// 例：原价 10.40、用 50 积分抵 0.50 元 → 应录 Price="9.90"、PricePoints=50；
// 若把原价 10.40 填进 Price 又填 PricePoints=50，就变成现金按原价收、积分再扣一份价值的双重计费。
// 录入自校：entity.ParseYuanToFen(Price) + entity.PointsValueFen(PricePoints) == 期望原价分。
type CreateSKUInput struct {
	ProductID   int64
	SKUCode     string
	Title       string
	SpecsJSON   json.RawMessage
	Price       string
	PricePoints int64
	StockQty    int
	Status      int16
	DeliverType *int16
	ContentURL  *string
}

// CreateSKU 店员创建 SKU。
// CreateSKU 店员创建 SKU。
func (u *Service) CreateSKU(ctx context.Context, actorID string, in CreateSKUInput) (*entity.WysMallSKU, error) {
	p, err := u.repo.GetProduct(ctx, in.ProductID)
	if err != nil {
		return nil, err
	}
	if err := u.requireCatalogWrite(ctx, actorID, p.StoreID); err != nil {
		return nil, err
	}
	price, err := normalizeMoney(in.Price)
	if err != nil {
		return nil, ErrInvalidPrice
	}
	code := strings.TrimSpace(in.SKUCode)
	if code == "" {
		return nil, errors.New("sku_code 不能为空")
	}
	specs := in.SpecsJSON
	if len(specs) == 0 {
		specs = json.RawMessage(`{}`)
	}
	if in.PricePoints < 0 {
		return nil, ErrInvalidPrice
	}
	sku := &entity.WysMallSKU{
		ProductID:   p.ProductID,
		SKUCode:     code,
		Title:       strings.TrimSpace(in.Title),
		Specs:       specs,
		Price:       price,
		PricePoints: in.PricePoints,
		Status:      in.Status,
	}
	if sku.Status != entity.MallSKUOn && sku.Status != entity.MallSKUOff {
		sku.Status = entity.MallSKUOff
	}
	switch p.Kind {
	case entity.MallKindPhysical:
		if in.StockQty < 0 {
			return nil, ErrInvalidQty
		}
		sku.StockQty = in.StockQty
		sku.DeliverType = nil
		sku.ContentURL = nil
	case entity.MallKindVirtual:
		sku.StockQty = 0
		if in.DeliverType == nil {
			return nil, ErrInvalidKind
		}
		dt := *in.DeliverType
		if dt != entity.MallDeliverRedeemCode && dt != entity.MallDeliverContentURL {
			return nil, ErrInvalidKind
		}
		sku.DeliverType = &dt
		if dt == entity.MallDeliverContentURL {
			if in.ContentURL == nil || strings.TrimSpace(*in.ContentURL) == "" {
				return nil, errors.New("内容地址不能为空")
			}
			url := strings.TrimSpace(*in.ContentURL)
			sku.ContentURL = &url
		}
	default:
		return nil, ErrInvalidKind
	}
	if err := u.repo.CreateSKU(ctx, sku); err != nil {
		return nil, err
	}
	return sku, nil
}

// AddVirtualCodes 店员导入兑换码。
// AddVirtualCodes 店员导入兑换码。
func (u *Service) AddVirtualCodes(ctx context.Context, actorID string, skuID int64, codes []string) error {
	sku, err := u.repo.GetSKU(ctx, skuID)
	if err != nil {
		return err
	}
	p, err := u.repo.GetProduct(ctx, sku.ProductID)
	if err != nil {
		return err
	}
	if p.Kind != entity.MallKindVirtual || sku.DeliverType == nil || *sku.DeliverType != entity.MallDeliverRedeemCode {
		return ErrInvalidKind
	}
	if err := u.requireCatalogWrite(ctx, actorID, p.StoreID); err != nil {
		return err
	}
	return u.repo.AddVirtualCodes(ctx, skuID, codes)
}

// GetShelfProduct 买家读一门店的在售商品及上架规格。下架、错店、已删都当不存在。
// GetShelfProduct 买家读一门店的在售商品及上架规格。下架、错店、已删都当不存在。
func (u *Service) GetShelfProduct(ctx context.Context, storeID int, productID int64) (*entity.MallProductDetail, error) {
	if u.remoteCatalog != nil {
		return u.getShelfProductRemote(ctx, storeID, productID)
	}
	if storeID <= 0 {
		return nil, access.ErrInvalidStoreID
	}
	if productID <= 0 {
		return nil, ErrNotFound
	}
	p, err := u.repo.GetProduct(ctx, productID)
	if err != nil {
		return nil, err
	}
	if p.StoreID != storeID || p.Status != entity.MallProductOnShelf {
		return nil, ErrNotFound
	}
	skus, err := u.repo.ListOnShelfSKUs(ctx, productID)
	if err != nil {
		return nil, err
	}
	offers := make([]entity.MallSKUOffer, 0, len(skus))
	for _, s := range skus {
		specs := s.Specs
		if len(specs) == 0 {
			specs = json.RawMessage(`{}`)
		}
		available := s.StockQty - s.LockedQty
		if available < 0 {
			available = 0
		}
		offers = append(offers, entity.MallSKUOffer{
			SKUID:       s.SKUID,
			Title:       s.Title,
			Specs:       specs,
			Price:       s.Price,
			PricePoints: s.PricePoints,
			PaymentMode: entity.MallSKUPaymentMode(s.Price, s.PricePoints),
			StockQty:    available,
			DeliverType: s.DeliverType,
		})
	}
	return &entity.MallProductDetail{Product: *p, SKUs: offers}, nil
}

// ListShelfItems 买家分页浏览在售扁平行。page 从 1 起，默认每页 10。
// ListShelfItems 买家分页浏览在售扁平行。page 从 1 起，默认每页 10。
func (u *Service) ListShelfItems(ctx context.Context, storeID, page, size int) ([]entity.MallShelfItem, int64, error) {
	if u.remoteCatalog != nil {
		return u.listShelfItemsRemote(ctx, storeID, page, size)
	}
	if storeID <= 0 {
		return nil, 0, access.ErrInvalidStoreID
	}
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 10
	}
	if size > 100 {
		size = 100
	}
	offset := (page - 1) * size
	return u.repo.ListShelfItems(ctx, storeID, offset, size)
}

// UpsertCart 买家改购物车数量。
