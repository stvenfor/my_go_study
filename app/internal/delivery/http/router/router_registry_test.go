// router_registry_test.go 全局路由注册表护栏。
//
// 与 domain_routes_test.go 的分工：
//   - domain_routes_test.go 按批次固化「切片前后路由逐条一致」（防丢路由）；
//   - 本文件不关心具体条目，只守两条**结构性**规则：
//     R1 路径唯一：所有域挂到同一个 engine 上不得出现重复的 method+path。
//     gin 在重复注册时会 panic，所以这里同时验证「没有域偷偷占了别人的前缀」。
//     R2 业务路由必须带鉴权链：除显式白名单（渠道回调 / 公开字典）外，
//     每条业务路由请求都必须先经过 SessionAuth 中间件。
//
// 这两条规则是垂直切片最容易破坏的：新增域复制粘贴 router.go 时漏挂
// shared.SessionAuthChain，路由能跑、鉴权没了。
package router

import (
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"

	"app/internal/access"
	"app/internal/after_sales"
	"app/internal/article"
	"app/internal/club"
	"app/internal/community"
	"app/internal/deal_invoice"
	"app/internal/device"
	"app/internal/home"
	"app/internal/life_service"
	"app/internal/mall"
	"app/internal/membership"
	"app/internal/mine_service"
	"app/internal/music"
	"app/internal/new_car_follow"
	"app/internal/payment"
	"app/internal/points"
	"app/internal/purchase_calculator"
	"app/internal/region"
	"app/internal/shared"
	"app/internal/short_video"
	"app/internal/transaction"
	"app/internal/transliter"
	"app/internal/used_car"
	"app/internal/wallet"
	"common/config"
	"github.com/gin-gonic/gin"
)

// publicRoutes 免 SessionAuth 的路由白名单（method+path）。
//
// 只允许两类：
//  1. 渠道回调——信任来源是验签，渠道没有会话；
//  2. 公开数据——不涉及用户私有数据（购车计算器商品、行政区划）。
//
// 往这里加条目必须先说明为什么不存在身份维度，否则就是鉴权漏洞。
var publicRoutes = map[string]string{
	"POST /api/v1/payments/notify/alipay":      "支付宝异步回调，验签即信任",
	"POST /api/v1/payments/notify/wechat":      "微信支付回调，验签即信任",
	"GET /api/v1/purchase-calculator/products": "购车金融产品字典，公开数据",
	"POST /api/v1/purchase-calculator/quote":   "试算不落库、不含用户数据",
	// 文章详情：公开可读，但走 OptionalSessionAuthChain —— 带凭据时仍保留真实身份，
	// 用于个性化字段与阅读统计；不强制登录是有意为之。
	"GET /api/v1/articles/:id": "文章详情公开可读（可选身份）",
}

// allDomainRouters 汇总当前所有已切片的域（批 1~3 + 后续新增域）。
// 新增域时必须在这里登记，否则 R1/R2 覆盖不到它。
func allDomainRouters(sessionAuth gin.HandlerFunc) []shared.Registrable {
	out := []shared.Registrable{
		access.NewRouter(access.NewService(nil), sessionAuth, nil),
		home.NewRouter(home.NewService(nil, nil), sessionAuth, nil),
		points.NewRouter(points.NewService(nil, nil), sessionAuth, nil),
		wallet.NewRouter(wallet.NewService(nil), sessionAuth, nil),
		used_car.NewRouter(used_car.NewService(nil, nil), sessionAuth, nil),
		new_car_follow.NewRouter(new_car_follow.NewService(nil, nil), sessionAuth, nil),
		after_sales.NewRouter(after_sales.NewService(nil, nil), sessionAuth, nil),
		deal_invoice.NewRouter(deal_invoice.NewService(nil, nil), sessionAuth, nil),
		mall.NewRouter(mall.NewService(nil, nil, nil, nil), sessionAuth, nil),
		membership.NewRouter(membership.NewService(nil, nil, nil, nil, nil, ""), sessionAuth, nil),
		community.NewRouter(community.NewService(nil, nil, nil), sessionAuth, nil, false),
		short_video.NewRouter(short_video.NewService(nil, nil, false, "dev"), sessionAuth, nil),
		transaction.NewRouter(transaction.NewService(nil), sessionAuth, nil),
		payment.NewRouter(payment.NewService(config.ThirdPartyConfig{}, nil), sessionAuth, nil),
		article.NewRouter(article.NewService(nil, nil), sessionAuth, nil),
		club.NewRouter(club.NewService(nil), sessionAuth, nil),
		device.NewRouter(device.NewService(nil), sessionAuth, nil),
		music.NewRouter(music.NewService(nil), sessionAuth, nil),
		mine_service.NewRouter(mine_service.NewService(nil), sessionAuth, nil),
		life_service.NewRouter(life_service.NewService(nil), sessionAuth, nil),
		region.NewRouter(region.NewService(nil), sessionAuth, nil),
		transliter.NewRouter(transliter.NewService(nil), sessionAuth, nil),
	}
	// 购车计算器是公开域（无 sessionAuth 入参），单独挂。
	out = append(out, purchase_calculator.NewRouter(purchase_calculator.NewService(nil)))
	return out
}

// TestRouteRegistryUnique 所有域挂到同一 engine 不得有重复 method+path。
//
// gin 对同一 method+path 重复注册会 panic（"handlers are already registered"），
// 所以这里把 panic 转成可读的失败信息，而不是让整个测试包崩掉。
func TestRouteRegistryUnique(t *testing.T) {
	gin.SetMode(gin.TestMode)

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("路由重复注册（同一个 method+path 被两个域挂载）：%v", r)
			}
		}()
		engine := gin.New()
		for _, d := range allDomainRouters(func(c *gin.Context) { c.Next() }) {
			d.Register(engine)
		}
		if n := len(engine.Routes()); n == 0 {
			t.Fatal("没有注册任何路由：域列表或 sessionAuth 门控有问题")
		}
	}()
}

// TestBusinessRoutesHaveSessionAuth 每条业务路由都必须先过 SessionAuth。
//
// 做法：sessionAuth 只打标记不拦断，随后请求每条路由；handler 因为依赖为 nil
// 可能 panic，但 panic 发生在标记之后，所以「标记没打上」= 这条路由没有鉴权链。
func TestBusinessRoutesHaveSessionAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var authed map[string]bool
	auth := func(c *gin.Context) {
		authed[c.FullPath()] = true
		c.Next()
	}

	// 先在一个临时 engine 上拿路由清单（handler 不执行）。
	collector := gin.New()
	for _, d := range allDomainRouters(auth) {
		d.Register(collector)
	}
	routes := collector.Routes()

	authed = make(map[string]bool, len(routes))
	engine := gin.New()
	engine.Use(gin.CustomRecovery(func(c *gin.Context, _ any) { c.AbortWithStatus(http.StatusInternalServerError) }))
	for _, d := range allDomainRouters(auth) {
		d.Register(engine)
	}

	for _, rt := range routes {
		key := rt.Method + " " + rt.Path
		if _, ok := publicRoutes[key]; ok {
			continue
		}
		reqPath := concretePath(rt.Path)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(rt.Method, reqPath, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(w, req)

		// FullPath 在 handler 内是带参数的模板，与 rt.Path 一致。
		if !authed[rt.Path] {
			t.Errorf("路由缺 SessionAuth 链（既不在白名单也没经过鉴权中间件）：%s", key)
		}
	}

	// 白名单里登记了但实际不存在的路由，说明白名单腐化（可能已被删/改名）。
	live := make(map[string]bool, len(routes))
	for _, rt := range routes {
		live[rt.Method+" "+rt.Path] = true
	}
	for key, why := range publicRoutes {
		if !live[key] {
			t.Errorf("白名单条目已失效（路由不存在）：%s（理由：%s）", key, why)
		}
	}
}

// concretePath 把 gin 的 :param / *wildcard 模板换成可直接请求的路径。
func concretePath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		switch {
		case strings.HasPrefix(seg, ":"):
			parts[i] = "1"
		case strings.HasPrefix(seg, "*"):
			parts[i] = "x"
		}
	}
	return strings.Join(parts, "/")
}
