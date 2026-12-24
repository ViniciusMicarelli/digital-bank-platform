package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
)

func TestMaxConnsFromEnv(t *testing.T) {
	cases := []struct {
		value   string
		set     bool
		want    int
		wantErr string
	}{
		{set: false, want: 0},
		{value: "", set: true, want: 0},
		{value: "2", set: true, want: 2},
		{value: " 25 ", set: true, want: 25},
		{value: "1", set: true, wantErr: "at least 2"},
		{value: "0", set: true, wantErr: "DB_MAX_CONNS=0"},
		{value: "-4", set: true, wantErr: "at least 2"},
		{value: "ten", set: true, wantErr: "not a whole number"},
	}
	for _, c := range cases {
		t.Run(c.value, func(t *testing.T) {
			if c.set {
				t.Setenv("DB_MAX_CONNS", c.value)
			} else {
				t.Setenv("DB_MAX_CONNS", "")
			}
			got, err := postgres.MaxConnsFromEnv()
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) || !strings.Contains(err.Error(), "DB_MAX_CONNS") {
					t.Fatalf("err = %v, want it to mention DB_MAX_CONNS and %q", err, c.wantErr)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %d, %v; want %d", got, err, c.want)
			}
		})
	}
}

// A pool of one is refused before any connection is tried, so the failure is
// instant and names the variable (the service exits at start-up).
func TestConnectRefusesTinyPool(t *testing.T) {
	ctx := context.Background()
	const url = "postgres://bank:bank@127.0.0.1:1/none?sslmode=disable"

	t.Setenv("DB_MAX_CONNS", "1")
	if _, err := postgres.Connect(ctx, url); err == nil || !strings.Contains(err.Error(), "DB_MAX_CONNS=1") {
		t.Fatalf("Connect err = %v", err)
	}
	t.Setenv("DB_MAX_CONNS", "")
	for _, n := range []int{1, -1} {
		if _, err := postgres.ConnectMax(ctx, url, n); err == nil || !strings.Contains(err.Error(), "at least 2") {
			t.Fatalf("ConnectMax(%d) err = %v", n, err)
		}
	}
}
