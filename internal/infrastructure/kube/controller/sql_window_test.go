package controller_test

import (
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"

	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/controller"
)

func TestOutsideWindow(t *testing.T) {
	first := metav1.NewTime(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC))
	before, at, after := metav1.NewTime(first.Add(-time.Second)), first, metav1.NewTime(first.Add(time.Second))
	windowOf := func(point *metav1.Time) *cnpg.ObjectStore {
		return &cnpg.ObjectStore{Status: cnpg.ObjectStoreStatus{
			ServerRecoveryWindow: map[string]cnpg.RecoveryWindow{"server": {FirstRecoverabilityPoint: point}},
		}}
	}
	cases := map[string]struct {
		store   *cnpg.ObjectStore
		server  string
		stopped *metav1.Time
		want    bool
	}{
		"ended before the oldest point":   {windowOf(&first), "server", &before, true},
		"ended at the oldest point":       {windowOf(&first), "server", &at, false},
		"ended after the oldest point":    {windowOf(&first), "server", &after, false},
		"window without a first point":    {windowOf(nil), "server", &before, false},
		"server the plugin has no window": {windowOf(&first), "another", &before, false},
		"backup without an end":           {windowOf(&first), "server", nil, false},
	}
	for name, tc := range cases {
		backup := &cnpg.Backup{Status: cnpg.BackupStatus{StoppedAt: tc.stopped}}
		if got := controller.OutsideWindow(tc.store, tc.server, backup); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestStoreEgress(t *testing.T) {
	cases := map[string]struct {
		store  sql.BackupStore
		ranges []string
		port   int32
		needed bool
	}{
		"no store":           {sql.BackupStore{}, nil, 0, false},
		"egress ranges only": {sql.BackupStore{EgressCIDRs: []string{"192.0.2.0/24"}}, nil, 0, false},
		"a host name opens every address": {
			sql.BackupStore{Endpoint: "https://s3.example.test:9000", Bucket: "b"}, []string{"0.0.0.0/0"}, 9000, true},
		"a provider's endpoint opens every address": {sql.BackupStore{Bucket: "b"}, []string{"0.0.0.0/0"}, 443, true},
		"an address names itself": {
			sql.BackupStore{Endpoint: "http://192.0.2.7", Bucket: "b"}, []string{"192.0.2.7/32"}, 80, true},
		"ranges narrow a host name": {
			sql.BackupStore{Endpoint: "https://s3.example.test", Bucket: "b", EgressCIDRs: []string{"192.0.2.0/24", "198.51.100.0/24"}},
			[]string{"192.0.2.0/24", "198.51.100.0/24"}, 443, true},
	}
	for name, tc := range cases {
		rule, needed := controller.StoreEgress(tc.store)
		if needed != tc.needed {
			t.Errorf("%s: needed = %v", name, needed)
			continue
		}
		var ranges []string
		for _, peer := range rule.To {
			ranges = append(ranges, peer.IPBlock.CIDR)
		}
		if !slices.Equal(ranges, tc.ranges) || (needed && (len(rule.Ports) != 1 || rule.Ports[0].Port.IntVal != tc.port)) {
			t.Errorf("%s: rule = %+v, want %v on port %d", name, rule, tc.ranges, tc.port)
		}
	}
}
