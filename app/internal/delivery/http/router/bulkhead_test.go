// bulkhead_test.go 路由级 bulkhead 的容量汇总护栏。
//
// 容量从「router.go 里硬编码一张表」改成「域自己声明、Setup 汇总」后，
// 最怕的是某个域悄悄不再声明、或者两个域抢同一前缀把上限抬高。
// 这里把这两件事都钉住。
package router

import (
	"testing"

	"app/internal/mall"
	"app/internal/shared"
	"app/internal/transaction"
	"github.com/gin-gonic/gin"
)

// TestBulkheadHeavyDomainsDeclared 重接口域必须声明 bulkhead 容量。
func TestBulkheadHeavyDomainsDeclared(t *testing.T) {
	cases := map[string]shared.Registrable{
		"mall":        mall.NewRouter(nil, nil, nil),
		"transaction": transaction.NewRouter(nil, nil, nil),
	}
	for name, r := range cases {
		b, ok := r.(shared.Bulkhead)
		if !ok {
			t.Fatalf("%s 域未实现 shared.Bulkhead：重接口没有并发上限", name)
		}
		limits := b.BulkheadLimits()
		if len(limits) == 0 {
			t.Fatalf("%s 域 BulkheadLimits() 为空", name)
		}
		for prefix, n := range limits {
			if n <= 0 {
				t.Fatalf("%s 域前缀 %s 的上限必须为正数，实际 %d", name, prefix, n)
			}
		}
	}
}

// TestCollectBulkheadLimitsMerges 汇总后三类前缀都要在，且空输入退化为 nil（直通）。
func TestCollectBulkheadLimitsMerges(t *testing.T) {
	got := collectBulkheadLimits([]shared.Registrable{
		mall.NewRouter(nil, nil, nil),
		transaction.NewRouter(nil, nil, nil),
	}, nil)
	for _, want := range []string{"/api/v1/mall", "/api/v1/transactions", "/api/v1/search"} {
		if got[want] <= 0 {
			t.Fatalf("汇总结果缺少前缀 %s：%v", want, got)
		}
	}
	if n := collectBulkheadLimits(nil, nil); n != nil {
		t.Fatalf("没有任何域声明时应返回 nil（直通），实际 %v", n)
	}
}

// TestCollectBulkheadLimitsConflictTakesSmaller 同一前缀冲突取较小值（保守优先）。
func TestCollectBulkheadLimitsConflictTakesSmaller(t *testing.T) {
	got := collectBulkheadLimits([]shared.Registrable{
		fixedBulkhead{"/x": 64},
		fixedBulkhead{"/x": 8},
	}, nil)
	if got["/x"] != 8 {
		t.Fatalf("冲突前缀应取较小值 8，实际 %d", got["/x"])
	}
}

// fixedBulkhead 测试替身：只实现 Registrable + Bulkhead。
type fixedBulkhead map[string]int

func (f fixedBulkhead) Register(*gin.Engine) {}

func (f fixedBulkhead) BulkheadLimits() map[string]int { return map[string]int(f) }
