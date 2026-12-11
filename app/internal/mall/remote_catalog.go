// remote_catalog.go 商品读路径的远程委托（mall_split.mode != monolith 时启用）。
//
// 为什么放在 mall 包而不是改 handler：
//   - handler / router 依赖 *mall.Service 的地方有十几处，逐个换接口侵入大；
//   - 依赖方向要求 mall → catalog（契约），把委托点收在 Service 内部最窄；
//   - 回滚只需 SetRemoteCatalog(nil) 或把 mode 改回 monolith，零数据影响。
package mall

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	catalogv1 "app/api/gen/go/catalog/v1"
	"app/internal/access"
	"app/internal/catalog"
	"model/entity"
)

// SetRemoteCatalog 注入远程商品目录；nil 表示直连本地仓储（默认）。
func (u *Service) SetRemoteCatalog(c catalog.Service) {
	if u != nil {
		u.remoteCatalog = c
	}
}

// RemoteCatalogEnabled 当前是否走远程目录（健康检查/日志用）。
func (u *Service) RemoteCatalogEnabled() bool {
	return u != nil && u.remoteCatalog != nil
}

func (u *Service) getShelfProductRemote(ctx context.Context, storeID int, productID int64) (*entity.MallProductDetail, error) {
	if storeID <= 0 {
		return nil, access.ErrInvalidStoreID
	}
	if productID <= 0 {
		return nil, ErrNotFound
	}
	p, err := u.remoteCatalog.GetProduct(ctx, &catalogv1.GetProductRequest{
		ProductId: productID,
		StoreId:   int32(storeID),
	})
	if err != nil {
		return nil, remoteCatalogError(err)
	}
	return productDetailFromProto(p), nil
}

func (u *Service) listShelfItemsRemote(ctx context.Context, storeID, page, size int) ([]entity.MallShelfItem, int64, error) {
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
	resp, err := u.remoteCatalog.ListShelfItems(ctx, &catalogv1.ListShelfItemsRequest{
		StoreId: int32(storeID),
		Page:    int32(page),
		Size:    int32(size),
	})
	if err != nil {
		return nil, 0, remoteCatalogError(err)
	}
	out := make([]entity.MallShelfItem, 0, len(resp.GetItems()))
	for _, it := range resp.GetItems() {
		out = append(out, entity.MallShelfItem{
			ProductID:   it.GetProductId(),
			SKUID:       it.GetSkuId(),
			Title:       it.GetTitle(),
			CoverURL:    it.GetCoverUrl(),
			CoverAspect: it.GetCoverAspect(),
			Price:       it.GetPrice(),
			PricePoints: it.GetPricePoints(),
		})
	}
	return out, resp.GetTotal(), nil
}

// remoteCatalogError 把 catalog 领域错误转回 mall 侧错误，
// 保证 handler 的分支（NotFound / 库存不足）在两种模式下行为一致。
func remoteCatalogError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, catalog.ErrProductNotFound):
		return ErrNotFound
	default:
		return err
	}
}

func productDetailFromProto(p *catalogv1.Product) *entity.MallProductDetail {
	if p == nil {
		return nil
	}
	product := entity.WysMallProduct{
		ProductID:   p.GetProductId(),
		StoreID:     int(p.GetStoreId()),
		Kind:        int16(p.GetKind()),
		Title:       p.GetTitle(),
		CoverAspect: p.GetCoverAspect(),
		Status:      int16(p.GetStatus()),
		CreatedAt:   time.Unix(p.GetCreatedAtUnix(), 0),
		UpdatedAt:   time.Unix(p.GetUpdatedAtUnix(), 0),
	}
	if p.CategoryId != nil {
		cid := *p.CategoryId
		product.CategoryID = &cid
	}
	if p.GetCoverUrl() != "" {
		cover := p.GetCoverUrl()
		product.CoverURL = &cover
	}

	offers := make([]entity.MallSKUOffer, 0, len(p.GetSkus()))
	for _, s := range p.GetSkus() {
		specs := json.RawMessage(s.GetSpecsJson())
		if len(specs) == 0 {
			specs = json.RawMessage(`{}`)
		}
		offers = append(offers, entity.MallSKUOffer{
			SKUID:       s.GetSkuId(),
			Title:       s.GetTitle(),
			Specs:       specs,
			Price:       s.GetPrice(),
			PricePoints: s.GetPricePoints(),
			PaymentMode: entity.MallSKUPaymentMode(s.GetPrice(), s.GetPricePoints()),
			StockQty:    int(s.GetAvailableQty()),
		})
	}
	return &entity.MallProductDetail{Product: product, SKUs: offers}
}
