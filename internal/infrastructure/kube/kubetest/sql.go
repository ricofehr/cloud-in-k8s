package kubetest

import (
	"context"
	"testing"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

const (
	// SQLPublicAddress is the address the simulated backend gives every instance that asks
	// for a public one.
	SQLPublicAddress = "203.0.113.20"

	// SQLImage16 and SQLImage17 are the images the test configuration runs the two database
	// versions with.
	SQLImage16 = "registry.example.test/postgresql:16@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	SQLImage17 = "registry.example.test/postgresql:17@sha256:2222222222222222222222222222222222222222222222222222222222222222"

	serverCACertificate = "-----BEGIN CERTIFICATE-----\nsimulated server CA\n-----END CERTIFICATE-----\n"
)

// SQLConfig returns the Cloud SQL configuration tests run with: the backend enabled, two
// database versions, two tiers and three flags.
func SQLConfig() sql.Config {
	return sql.Config{
		Enabled: true, InstanceQuota: 3, CNPGNamespace: sql.DefaultCNPGNamespace, StorageClass: "fast",
		Images: map[string]string{"POSTGRES_16": SQLImage16, "POSTGRES_17": SQLImage17},
		Catalog: sql.Catalog{
			Versions: []string{"POSTGRES_16", "POSTGRES_17"},
			Tiers: []sql.Tier{
				{Name: "db-f1-micro", MilliCPU: 1000, RAMBytes: 645922816, DiskQuotaGB: 3070},
				{Name: "db-g1-small", MilliCPU: 1000, RAMBytes: 1745879040, DiskQuotaGB: 3070},
			},
			Flags: []sql.Flag{
				{Name: "max_connections", Type: sql.FlagInteger, Min: 14, Max: 262143, RequiresRestart: true},
				{Name: "log_connections", Type: sql.FlagBoolean},
				{Name: "timezone", Type: sql.FlagString},
			},
		},
	}
}

// StartSQLSimulator plays the part of the SQL controller, which does not exist yet: it reports
// every instance, database, user and backup run as realised, as a controller does once
// CloudNativePG runs the cluster: a backup run succeeds, a restore is done. An instance becomes
// RUNNABLE with a public address when it asks for one. It runs no database.
func (e *Env) StartSQLSimulator(t testing.TB) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(simulatorInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !e.simulatorPaused.Load() {
					e.simulateSQL(ctx)
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
}

// markReady reports a status as acted on at the generation, and whether that changed it.
func markReady(status *v1alpha1.ComputeStatus, generation int64) bool {
	if status.ObservedGeneration == generation && apimeta.IsStatusConditionTrue(status.Conditions, v1alpha1.ConditionReady) {
		return false
	}
	status.ObservedGeneration = generation
	apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue, Reason: v1alpha1.ReasonProvisioned, ObservedGeneration: generation,
	})
	return true
}

// simulateSQL makes one pass over the SQL objects. Errors are left for the next pass: they
// come from racing with the gateway, or from the test ending.
func (e *Env) simulateSQL(ctx context.Context) {
	instances := &v1alpha1.SQLInstanceList{}
	_ = e.Client.List(ctx, instances)
	for i := range instances.Items {
		instance := &instances.Items[i]
		if !instance.DeletionTimestamp.IsZero() || !markReady(&instance.Status.ComputeStatus, instance.Generation) {
			continue
		}
		instance.Status.State, instance.Status.GCEZone, instance.Status.SecondaryGCEZone = sql.StateRunnable, Zone, ""
		if sql.Availability(instance.Spec.Settings.AvailabilityType) == sql.Regional {
			instance.Status.SecondaryGCEZone = Zone
		}
		if instance.Spec.Restore != nil {
			instance.Status.RestoredSequence = instance.Spec.Restore.Sequence
		}
		instance.Status.ServerCACert = &v1alpha1.SQLServerCACert{Cert: serverCACertificate, CommonName: "simulated server CA"}
		instance.Status.IPAddresses = nil
		if instance.Spec.Settings.IPConfiguration.IPv4Enabled {
			instance.Status.IPAddresses = []v1alpha1.SQLIPAddress{{Type: sql.AddressPrimary, IPAddress: SQLPublicAddress}}
		}
		_ = e.Client.Status().Update(ctx, instance)
	}
	runs := &v1alpha1.SQLBackupRunList{}
	_ = e.Client.List(ctx, runs)
	for i := range runs.Items {
		run := &runs.Items[i]
		if !run.DeletionTimestamp.IsZero() || !markReady(&run.Status.ComputeStatus, run.Generation) {
			continue
		}
		started := metav1.Now()
		run.Status.Phase, run.Status.StartTime, run.Status.EndTime = sql.BackupSuccessful, &started, &started
		_ = e.Client.Status().Update(ctx, run)
	}
	databases := &v1alpha1.SQLDatabaseList{}
	_ = e.Client.List(ctx, databases)
	for i := range databases.Items {
		if database := &databases.Items[i]; database.DeletionTimestamp.IsZero() && markReady(&database.Status, database.Generation) {
			_ = e.Client.Status().Update(ctx, database)
		}
	}
	users := &v1alpha1.SQLUserList{}
	_ = e.Client.List(ctx, users)
	for i := range users.Items {
		if user := &users.Items[i]; user.DeletionTimestamp.IsZero() && markReady(&user.Status, user.Generation) {
			_ = e.Client.Status().Update(ctx, user)
		}
	}
}
