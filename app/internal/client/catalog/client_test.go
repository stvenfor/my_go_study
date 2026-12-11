package catalogclient

import (
	"errors"
	"testing"

	"app/internal/catalog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestMapError(t *testing.T) {
	cases := []struct {
		err    error
		target error
	}{
		{status.Error(codes.NotFound, "商品不存在"), catalog.ErrProductNotFound},
		{status.Error(codes.FailedPrecondition, "STOCK_SHORT: 库存不足"), catalog.ErrStockShort},
		{status.Error(codes.FailedPrecondition, "SKU_OFF_SHELF: 已下架"), catalog.ErrProductOffline},
		{status.Error(codes.InvalidArgument, "qty 非法"), catalog.ErrInvalidArgument},
	}
	for _, c := range cases {
		if got := mapError(c.err); !errors.Is(got, c.target) {
			t.Fatalf("mapError(%v) = %v, want 包含 %v", c.err, got, c.target)
		}
	}
}

func TestRetryableOnlyForTransportErrors(t *testing.T) {
	retryables := []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted}
	for _, code := range retryables {
		if !retryable(status.Error(code, "x")) {
			t.Fatalf("%v 应可重试", code)
		}
	}
	for _, code := range []codes.Code{codes.InvalidArgument, codes.NotFound, codes.FailedPrecondition} {
		if retryable(status.Error(code, "x")) {
			t.Fatalf("%v 不应重试", code)
		}
	}
}
