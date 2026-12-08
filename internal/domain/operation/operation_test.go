package operation

import (
	"encoding/base64"
	"testing"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func TestEncodeDecode(t *testing.T) {
	ref := Ref{Verb: VerbCreate, Kind: "Project", Name: "demo-project", UID: "uid-1"}
	got, err := Decode(ref.Encode())
	if err != nil || got != ref {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
}

func TestEncodeDecodeUpdate(t *testing.T) {
	ref := Ref{Verb: VerbUpdate, Kind: "ComputeFirewall", Namespace: "demo-project", Name: "allow-web", UID: "uid-1", Generation: 7}
	got, err := Decode(ref.Encode())
	if err != nil || got != ref {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
}

// Names issued before operations carried a generation must keep decoding.
func TestDecodeNameWithoutGeneration(t *testing.T) {
	id := base64.RawURLEncoding.EncodeToString([]byte(`{"v":"create","k":"Project","n":"demo-project","u":"uid-1"}`))
	want := Ref{Verb: VerbCreate, Kind: "Project", Name: "demo-project", UID: "uid-1"}
	if got, err := Decode(id); err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDecodeRejectsForeignNames(t *testing.T) {
	encode := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, id := range map[string]string{
		"not base64":                "cp.1234!",
		"not json":                  encode("hello"),
		"unknown verb":              encode(`{"v":"patch","k":"Project","n":"demo-project","u":"uid-1"}`),
		"missing uid":               encode(`{"v":"create","k":"Project","n":"demo-project"}`),
		"missing name":              encode(`{"v":"create","k":"Project","u":"uid-1"}`),
		"update without generation": encode(`{"v":"update","k":"Project","n":"demo-project","u":"uid-1"}`),
		"create with generation":    encode(`{"v":"create","k":"Project","n":"demo-project","u":"uid-1","g":2}`),
	} {
		if _, err := Decode(id); !apierror.Is(err, apierror.NotFound) {
			t.Errorf("%s: got %v, want NOT_FOUND", name, err)
		}
	}
}

func TestDerive(t *testing.T) {
	create := Ref{Verb: VerbCreate, Kind: "Project", Name: "demo-project", UID: "uid-1"}
	remove := Ref{Verb: VerbDelete, Kind: "Project", Name: "demo-project", UID: "uid-1"}
	update := Ref{Verb: VerbUpdate, Kind: "ComputeFirewall", Name: "allow-web", UID: "uid-1", Generation: 3}
	failure := apierror.New(apierror.Internal, "could not create the namespace")

	cases := []struct {
		name     string
		ref      Ref
		target   Snapshot
		want     State
		notFound bool
	}{
		{"change applied", create, Snapshot{Exists: true, UID: "uid-1", Ready: true}, State{Done: true}, false},
		{"still in progress", create, Snapshot{Exists: true, UID: "uid-1"}, State{}, false},
		{"change failed", create, Snapshot{Exists: true, UID: "uid-1", Failure: failure}, State{Done: true, Err: failure}, false},
		{"create target vanished", create, Snapshot{}, State{}, true},
		{"create target replaced", create, Snapshot{Exists: true, UID: "uid-2", Ready: true}, State{}, true},
		{"deletion completed", remove, Snapshot{}, State{Done: true}, false},
		{"deletion pending", remove, Snapshot{Exists: true, UID: "uid-1"}, State{}, false},
		{"deleted then recreated", remove, Snapshot{Exists: true, UID: "uid-2"}, State{Done: true}, false},
		{"update not acted on yet", update, Snapshot{Exists: true, UID: "uid-1", Ready: true, ObservedGeneration: 2}, State{}, false},
		{"update failure of an earlier version", update, Snapshot{Exists: true, UID: "uid-1", ObservedGeneration: 2, Failure: failure}, State{}, false},
		{"update being applied", update, Snapshot{Exists: true, UID: "uid-1", ObservedGeneration: 3}, State{}, false},
		{"update applied", update, Snapshot{Exists: true, UID: "uid-1", Ready: true, ObservedGeneration: 3}, State{Done: true}, false},
		{"update superseded", update, Snapshot{Exists: true, UID: "uid-1", Ready: true, ObservedGeneration: 4}, State{Done: true}, false},
		{"update failed", update, Snapshot{Exists: true, UID: "uid-1", ObservedGeneration: 3, Failure: failure}, State{Done: true, Err: failure}, false},
		{"update target vanished", update, Snapshot{}, State{}, true},
	}
	for _, tc := range cases {
		got, err := Derive(tc.ref, tc.target)
		if tc.notFound {
			if !apierror.Is(err, apierror.NotFound) {
				t.Errorf("%s: got %v, want NOT_FOUND", tc.name, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
}
