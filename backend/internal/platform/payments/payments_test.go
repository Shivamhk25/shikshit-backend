package payments

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSandboxOrdersStayPendingUntilSettled(t *testing.T) {
	s := NewSandbox()
	ctx := context.Background()
	if _, err := s.Status(ctx, "GW-1"); !errors.Is(err, ErrUnknownOrder) {
		t.Fatalf("unknown order = %v", err)
	}
	url, err := s.CreateOrder(ctx, Order{Ref: "GW-1", Amount: 100})
	if err != nil || url != s.CheckoutBase+"GW-1" {
		t.Fatalf("create = %q %v", url, err)
	}
	if r, _ := s.Status(ctx, "GW-1"); r.Status != Pending {
		t.Errorf("status = %+v", r)
	}
	at := time.Date(2026, 4, 5, 10, 0, 0, 0, time.UTC)
	if err := s.Settle("GW-1", Paid, at); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Status(ctx, "GW-1"); r.Status != Paid || !r.PaidAt.Equal(at) {
		t.Errorf("paid = %+v", r)
	}
	// creating the same order again does not reset it
	_, _ = s.CreateOrder(ctx, Order{Ref: "GW-1", Amount: 100})
	if r, _ := s.Status(ctx, "GW-1"); r.Status != Paid {
		t.Errorf("after re-create = %+v", r)
	}
	if _, err := s.CreateOrder(ctx, Order{Ref: "", Amount: 1}); err == nil {
		t.Error("an order without a reference was accepted")
	}
	if err := s.Settle("GW-1", "maybe", at); err == nil {
		t.Error("settled with an unknown status")
	}
}
