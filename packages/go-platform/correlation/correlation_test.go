package correlation_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/correlation"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

func TestContextID(t *testing.T) {
	ctx := context.Background()
	if got := correlation.ID(ctx); got != "" {
		t.Fatalf("empty ID = %q", got)
	}
	if got := correlation.ID(correlation.WithID(ctx, "existing-id")); got != "existing-id" {
		t.Fatalf("ID = %q", got)
	}
	if got := correlation.ID(ctx); got != "" {
		t.Fatal("parent context changed")
	}
}

func TestEnsure(t *testing.T) {
	for _, id := range []string{"", "existing-id"} {
		t.Run(id, func(t *testing.T) {
			ctx := correlation.Ensure(correlation.WithID(context.Background(), id))
			got := correlation.ID(ctx)
			if id != "" {
				if got != id {
					t.Fatalf("ID changed to %q", got)
				}
				return
			}
			parsed, err := uuid.Parse(got)
			if err != nil || parsed == uuid.Nil {
				t.Fatalf("invalid generated UUID %q: %v", got, err)
			}
			if correlation.ID(correlation.Ensure(ctx)) != got {
				t.Fatal("Ensure replaced generated ID")
			}
		})
	}
}

func TestServerInterceptor(t *testing.T) {
	for _, tc := range []struct {
		name string
		md   metadata.MD
		want string
	}{
		{"provided", metadata.Pairs("x-correlation-id", "incoming-id"), "incoming-id"},
		{"absent", nil, ""}, {"empty", metadata.Pairs("x-correlation-id", ""), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.md != nil {
				ctx = metadata.NewIncomingContext(ctx, tc.md)
			}
			sentinel := errors.New("handler result")
			called := false
			response, err := correlation.ServerInterceptor()(ctx, "request", &grpc.UnaryServerInfo{}, func(ctx context.Context, req any) (any, error) {
				called = true
				if req != "request" {
					t.Fatalf("request = %v", req)
				}
				got := correlation.ID(ctx)
				if tc.want != "" {
					if got != tc.want {
						t.Fatalf("handler ID = %q", got)
					}
				} else if parsed, err := uuid.Parse(got); err != nil || parsed == uuid.Nil {
					t.Fatalf("invalid generated ID %q: %v", got, err)
				}
				return "response", sentinel
			})
			if !called || response != "response" || !errors.Is(err, sentinel) {
				t.Fatalf("handler result = %v, %v; called=%v", response, err, called)
			}
		})
	}
}

func TestClientInterceptor(t *testing.T) {
	for _, id := range []string{"outgoing-id", ""} {
		t.Run(id, func(t *testing.T) {
			ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs("existing", "preserved"))
			if id != "" {
				ctx = correlation.WithID(ctx, id)
			}
			called := false
			sentinel := errors.New("invoker result")
			err := correlation.ClientInterceptor()(ctx, "/test.Method", "request", "reply", nil, func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, opts ...grpc.CallOption) error {
				called = true
				md, _ := metadata.FromOutgoingContext(ctx)
				got := md.Get("x-correlation-id")
				if id == "" {
					if len(got) != 0 {
						t.Fatalf("unexpected ID metadata: %v", got)
					}
				} else if len(got) != 1 || got[0] != id {
					t.Fatalf("ID metadata = %v", got)
				}
				if values := md.Get("existing"); len(values) != 1 || values[0] != "preserved" {
					t.Fatalf("existing metadata lost: %v", md)
				}
				if method != "/test.Method" || req != "request" || reply != "reply" || cc != nil || len(opts) != 1 {
					t.Fatal("invoker arguments changed")
				}
				return sentinel
			}, grpc.WaitForReady(true))
			if !called || !errors.Is(err, sentinel) {
				t.Fatalf("invoker called=%v, error=%v", called, err)
			}
		})
	}
}
