package orderclient

import (
	"errors"
	"testing"

	"app/internal/order"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestMapError(t *testing.T) {
	cases := []struct {
		err    error
		target error
	}{
		{status.Error(codes.NotFound, "订单不存在"), order.ErrOrderNotFound},
		{status.Error(codes.InvalidArgument, "参数非法"), order.ErrInvalidArgument},
		{status.Error(codes.FailedPrecondition, "状态不可支付"), order.ErrOrderNotPayable},
		{status.Error(codes.Unavailable, "下游不可用"), order.ErrCatalogUnavailable},
	}
	for _, c := range cases {
		if got := mapError(c.err); !errors.Is(got, c.target) {
			t.Fatalf("mapError(%v) = %v, want 包含 %v", c.err, got, c.target)
		}
	}
}
