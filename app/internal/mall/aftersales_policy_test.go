package mall

import (
	"testing"
	"time"

	"model/entity"
)

func TestCheckReturnEligibility(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	paidAt := now.Add(-48 * time.Hour)
	receivedAt := now.Add(-24 * time.Hour)
	baseOrder := &entity.WysMallOrder{
		OrderID: 1, Status: entity.MallOrderFulfilled, PaidAt: &paidAt, CreatedAt: paidAt.Add(-time.Hour),
	}
	physical := []entity.WysMallOrderItem{{ItemID: 1, Kind: entity.MallKindPhysical, Qty: 1}}
	virtual := []entity.WysMallOrderItem{{ItemID: 2, Kind: entity.MallKindVirtual, Qty: 1}}
	shipment := &entity.WysMallShipment{Status: entity.MallShipmentReceived, ReceivedAt: &receivedAt}
	policy := &entity.WysMallReturnPolicy{Returnable: 1, WindowDays: 7, RestockOnRefund: 1}

	cases := []struct {
		name string
		in   ReturnEligibilityInput
		want string
		ok   bool
	}{
		{
			name: "physical_ok",
			in:   ReturnEligibilityInput{Order: baseOrder, Items: physical, Shipment: shipment, Policy: policy, Now: now},
			ok:   true,
		},
		{
			name: "no_policy_denied",
			in:   ReturnEligibilityInput{Order: baseOrder, Items: virtual, Policy: nil, Now: now},
			want: ReturnReasonNoPolicy,
		},
		{
			name: "not_returnable",
			in:   ReturnEligibilityInput{Order: baseOrder, Items: virtual, Policy: &entity.WysMallReturnPolicy{Returnable: 0, WindowDays: 7}, Now: now},
			want: ReturnReasonNotReturnable,
		},
		{
			name: "physical_needs_signed",
			in:   ReturnEligibilityInput{Order: baseOrder, Items: physical, Policy: policy, Now: now},
			want: ReturnReasonNoSignedShipment,
		},
		{
			name: "window_expired",
			in: ReturnEligibilityInput{
				Order: baseOrder, Items: physical,
				Shipment: &entity.WysMallShipment{Status: entity.MallShipmentReceived, ReceivedAt: timePtr(now.Add(-8 * 24 * time.Hour))},
				Policy:   policy, Now: now,
			},
			want: ReturnReasonWindowExpired,
		},
		{
			name: "active_return_blocks",
			in: ReturnEligibilityInput{
				Order: baseOrder, Items: virtual, Policy: policy, Now: now,
				ExistingReturns: []entity.WysMallReturn{{Status: entity.MallReturnPending}},
			},
			want: ReturnReasonActiveExists,
		},
		{
			name: "fully_returned_blocks",
			in: ReturnEligibilityInput{
				Order: baseOrder, Policy: policy, Now: now,
				Items: []entity.WysMallOrderItem{{ItemID: 1, Kind: entity.MallKindVirtual, Qty: 1, ReturnedQty: 1}},
			},
			want: ReturnReasonFullyReturned,
		},
		{
			name: "unpaid_blocks",
			in: ReturnEligibilityInput{
				Order: &entity.WysMallOrder{Status: entity.MallOrderUnpaid, CreatedAt: now}, Items: virtual, Policy: policy, Now: now,
			},
			want: ReturnReasonOrderNotPaid,
		},
		{
			name: "virtual_uses_paid_at",
			in:   ReturnEligibilityInput{Order: baseOrder, Items: virtual, Policy: policy, Now: now},
			ok:   true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := CheckReturnEligibility(c.in)
			if got.Allowed != c.ok {
				t.Fatalf("Allowed=%v want %v (reason=%s)", got.Allowed, c.ok, got.ReasonCode)
			}
			if !c.ok && got.ReasonCode != c.want {
				t.Fatalf("reason=%s want %s", got.ReasonCode, c.want)
			}
			if c.ok && !got.RequiresReview {
				t.Fatal("可退单必须进人工审核")
			}
		})
	}
}

func TestProrateRefund(t *testing.T) {
	if got := prorateFen("10.00", 3, 1); got != 333 {
		t.Fatalf("fen=%d want 333", got)
	}
	if got := prorateFen("10.00", 3, 3); got != 1000 {
		t.Fatalf("fen=%d want 1000", got)
	}
	if got := proratePoints(300, 3, 2); got != 200 {
		t.Fatalf("points=%d want 200", got)
	}
	if got := prorateFen("10.00", 0, 1); got != 0 {
		t.Fatalf("fen=%d want 0", got)
	}
}

func timePtr(t time.Time) *time.Time { return &t }
