// Package payments is the payment-gateway interface (decision D8: the real gateway is chosen later). FEE-04 builds on
// the Provider interface and the Sandbox adapter here; a real adapter (Razorpay, PayU, ...) implements the same three
// methods and is wired in server.go instead of the sandbox.
package payments

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Statuses a gateway reports for an order.
const (
	Pending = "pending"
	Paid    = "paid"
	Failed  = "failed"
)

// ErrUnknownOrder is returned by Status for a reference the gateway has never seen.
var ErrUnknownOrder = errors.New("payments: unknown order")

// Order is what the school asks the gateway to collect. Amount is paise (INR).
type Order struct {
	Ref         string
	Amount      int
	Description string
}

// Result is what the gateway says about an order.
type Result struct {
	Status string
	PaidAt *time.Time
	Reason string // why it failed, when it did
}

// Provider is a payment gateway.
type Provider interface {
	// Name identifies the gateway in stored payments ("sandbox", "razorpay", ...).
	Name() string
	// CreateOrder registers an order and returns where the payer completes it.
	CreateOrder(ctx context.Context, o Order) (checkoutURL string, err error)
	// Status asks the gateway, now, what happened to an order.
	Status(ctx context.Context, ref string) (Result, error)
}

// Sandbox is a gateway for development and tests: orders stay pending until Settle says how they ended. It keeps
// orders in memory, so it is for a single server process only and forgets everything on restart.
type Sandbox struct {
	mu     sync.Mutex
	orders map[string]Result
	// CheckoutBase is the page the payer would be sent to; the sandbox has no real page.
	CheckoutBase string
}

// NewSandbox returns an empty sandbox gateway.
func NewSandbox() *Sandbox {
	return &Sandbox{orders: map[string]Result{}, CheckoutBase: "https://sandbox.payments.invalid/checkout/"}
}

// Name implements Provider.
func (s *Sandbox) Name() string { return "sandbox" }

// CreateOrder implements Provider.
func (s *Sandbox) CreateOrder(_ context.Context, o Order) (string, error) {
	if o.Ref == "" || o.Amount <= 0 {
		return "", errors.New("payments: sandbox order needs a reference and an amount")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.orders[o.Ref]; !ok {
		s.orders[o.Ref] = Result{Status: Pending}
	}
	return s.CheckoutBase + o.Ref, nil
}

// Status implements Provider.
func (s *Sandbox) Status(_ context.Context, ref string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.orders[ref]
	if !ok {
		return Result{}, ErrUnknownOrder
	}
	return r, nil
}

// Settle ends a sandbox order as paid (at the given time) or failed, as a real payer and gateway would.
func (s *Sandbox) Settle(ref, status string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.orders[ref]; !ok {
		return ErrUnknownOrder
	}
	switch status {
	case Paid:
		t := at
		s.orders[ref] = Result{Status: Paid, PaidAt: &t}
	case Failed:
		s.orders[ref] = Result{Status: Failed, Reason: "Declined in the sandbox."}
	default:
		return errors.New("payments: settle as paid or failed")
	}
	return nil
}
