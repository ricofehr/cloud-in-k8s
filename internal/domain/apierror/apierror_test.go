package apierror

import (
	"errors"
	"fmt"
	"testing"
)

func TestStatusCodes(t *testing.T) {
	want := map[Status][2]int{
		InvalidArgument: {400, 3}, FailedPrecondition: {400, 9}, Unauthenticated: {401, 16},
		PermissionDenied: {403, 7}, NotFound: {404, 5}, AlreadyExists: {409, 6}, Aborted: {409, 10},
		ResourceExhausted: {429, 8}, Internal: {500, 13}, Unimplemented: {501, 12}, Unavailable: {503, 14},
		PreconditionFailed: {412, 9},
	}
	if len(want) != len(statusCodes) {
		t.Fatalf("test covers %d statuses, package defines %d", len(want), len(statusCodes))
	}
	for status, codes := range want {
		if status.HTTPCode() != codes[0] || status.RPCCode() != codes[1] {
			t.Errorf("%s: got http %d rpc %d, want %v", status, status.HTTPCode(), status.RPCCode(), codes)
		}
	}
}

func TestFrom(t *testing.T) {
	wrapped := fmt.Errorf("context: %w", New(NotFound, "project %q not found", "p"))
	if got := From(wrapped); got.Status != NotFound || got.Message != `project "p" not found` {
		t.Errorf("wrapped API error not preserved: %v", got)
	}
	got := From(errors.New("dial tcp 198.51.100.1:6443: refused"))
	if got.Status != Internal || got.Message != "internal error" {
		t.Errorf("foreign error leaked: %v", got)
	}
	if !Is(wrapped, NotFound) || Is(wrapped, Aborted) {
		t.Error("Is does not match on status")
	}
}
