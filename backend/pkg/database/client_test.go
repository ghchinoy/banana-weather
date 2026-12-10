package database

import (
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestIsNotFound(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "ErrNotFound", err: ErrNotFound, want: true},
		{name: "wrapped ErrNotFound", err: fmt.Errorf("lookup failed: %w", ErrNotFound), want: true},
		{name: "gRPC NotFound", err: status.Error(codes.NotFound, "doc missing"), want: true},
		{name: "gRPC Unavailable", err: status.Error(codes.Unavailable, "transient"), want: false},
		{name: "generic error", err: errors.New("connection reset"), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsNotFound(tc.err); got != tc.want {
				t.Errorf("IsNotFound(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestUpsertCachedLocation_RequiresID(t *testing.T) {
	c := &Client{}
	if err := c.UpsertCachedLocation(t.Context(), Location{}); err == nil {
		t.Fatal("UpsertCachedLocation(empty ID) = nil, want error")
	}
}
