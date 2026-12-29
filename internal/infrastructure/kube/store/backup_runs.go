package store

import (
	"context"
	"slices"
	"strconv"

	"sigs.k8s.io/controller-runtime/pkg/client"

	domain "github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/cnpg"
	"github.com/ricofehr/cloud-in-k8s/internal/infrastructure/kube/apis/v1alpha1"
)

// BackupRunIDLabel, on a Backup of the database cluster, holds the id of the on-demand run it
// was made for.
const BackupRunIDLabel = "cloudk8s.dev/backup-run-id"

// BackupRunIDOf is the id of the backup run a Backup stands for: the one it was made for when it
// is an on-demand run, else the time the schedule made it, in milliseconds, which is how ids
// look at Google too.
func BackupRunIDOf(backup *cnpg.Backup) int64 {
	if id, err := strconv.ParseInt(backup.Labels[BackupRunIDLabel], 10, 64); err == nil {
		return id
	}
	return backup.CreationTimestamp.UnixMilli()
}

// BackupRunStatus is the Google status of a backup run for the phase of a Backup.
func BackupRunStatus(phase string) string {
	switch phase {
	case "", cnpg.BackupPhasePending:
		return sql.BackupEnqueued
	case cnpg.BackupPhaseCompleted:
		return sql.BackupSuccessful
	case cnpg.BackupPhaseFailed:
		return sql.BackupFailed
	}
	return sql.BackupRunning
}

// SQLBackupRuns is the store of the backup runs of instances. The runs a caller asked for are
// custom resources of their own; the automated ones are the Backups the schedule of the
// database cluster makes, read where CloudNativePG keeps them. A run is addressed by its
// instance, the location, and its id written in decimal.
type SQLBackupRuns struct {
	client    client.Client
	onDemand  *Compute[sql.BackupRun, *v1alpha1.SQLBackupRun]
	instances *Compute[sql.Instance, *v1alpha1.SQLInstance]
}

// NewSQLBackupRuns returns the store of backup runs.
func NewSQLBackupRuns(kubeClient client.Client) *SQLBackupRuns {
	return &SQLBackupRuns{client: kubeClient, onDemand: newOnDemandBackupRuns(kubeClient), instances: NewSQLInstances(kubeClient)}
}

// Create records an on-demand run, which the platform then takes.
func (s *SQLBackupRuns) Create(ctx context.Context, run sql.BackupRun) (sql.BackupRun, error) {
	return s.onDemand.Create(ctx, run)
}

// Get returns a run of an instance: an on-demand one, else an automated one.
func (s *SQLBackupRuns) Get(ctx context.Context, projectID, instance, name string) (sql.BackupRun, error) {
	run, err := s.onDemand.Get(ctx, projectID, instance, name)
	if err == nil || !backupRunID.MatchString(name) {
		return run, err
	}
	automated, listErr := s.automated(ctx, projectID, instance)
	if listErr != nil {
		return sql.BackupRun{}, listErr
	}
	if index := slices.IndexFunc(automated, func(candidate sql.BackupRun) bool { return candidate.Name == name }); index >= 0 {
		return automated[index], nil
	}
	return sql.BackupRun{}, err
}

// ListIn lists the runs of an instance that are not being deleted, the automated ones included.
func (s *SQLBackupRuns) ListIn(ctx context.Context, projectID, instance string) ([]sql.BackupRun, error) {
	runs, err := s.onDemand.ListIn(ctx, projectID, instance)
	if err != nil {
		return nil, err
	}
	runs = slices.DeleteFunc(runs, func(run sql.BackupRun) bool { return run.Deleting })
	automated, err := s.automated(ctx, projectID, instance)
	if err != nil {
		return nil, err
	}
	return append(runs, automated...), nil
}

// Delete deletes a run: an on-demand one through its custom resource, whose finalizer deletes
// its Backup, an automated one through its Backup.
func (s *SQLBackupRuns) Delete(ctx context.Context, projectID, instance, name string) error {
	err := s.onDemand.Delete(ctx, projectID, instance, name)
	if err == nil || !backupRunID.MatchString(name) {
		return err
	}
	backups, listErr := s.backupsOf(ctx, projectID, instance)
	if listErr != nil {
		return listErr
	}
	for i := range backups.backups {
		if runName(&backups.backups[i]) == name {
			return mapError(client.IgnoreNotFound(s.client.Delete(ctx, &backups.backups[i])), "backup run "+name)
		}
	}
	return err
}

func runName(backup *cnpg.Backup) string { return strconv.FormatInt(BackupRunIDOf(backup), 10) }

// automated lists the runs of an instance that the schedule of its cluster made.
func (s *SQLBackupRuns) automated(ctx context.Context, projectID, instance string) ([]sql.BackupRun, error) {
	found, err := s.backupsOf(ctx, projectID, instance)
	if err != nil {
		return nil, err
	}
	var runs []sql.BackupRun
	for i := range found.backups {
		backup := &found.backups[i]
		if _, onDemand := backup.Labels[v1alpha1.OwnerUIDLabel]; onDemand || !backup.DeletionTimestamp.IsZero() {
			continue
		}
		runs = append(runs, automatedRun(projectID, found.instance, backup))
	}
	return runs, nil
}

// clusterBackups are the Backups made of the cluster of an instance.
type clusterBackups struct {
	instance sql.Instance
	backups  []cnpg.Backup
}

func (s *SQLBackupRuns) backupsOf(ctx context.Context, projectID, instanceName string) (clusterBackups, error) {
	instance, err := s.instances.Get(ctx, projectID, "", instanceName)
	if err != nil {
		return clusterBackups{}, err
	}
	list := &cnpg.BackupList{}
	if err := s.client.List(ctx, list, client.InNamespace(v1alpha1.ProjectNamespace(projectID))); err != nil {
		return clusterBackups{}, mapError(err, "backups of project "+projectID)
	}
	found := clusterBackups{instance: instance}
	for _, backup := range list.Items {
		if backup.Spec.Cluster.Name == instance.BackendName {
			found.backups = append(found.backups, backup)
		}
	}
	return found, nil
}

// automatedRun reads a run from the Backup the schedule made.
func automatedRun(projectID string, instance sql.Instance, backup *cnpg.Backup) sql.BackupRun {
	id := BackupRunIDOf(backup)
	run := sql.BackupRun{
		Meta: domain.Meta{
			ProjectID: projectID, Name: strconv.FormatInt(id, 10), UID: string(backup.UID), CreationTime: backup.CreationTimestamp.Time,
			Generation: 1, ObservedGeneration: 1,
		},
		ID: id, Instance: instance.Name, InstanceUID: instance.UID, Type: sql.BackupAutomated,
		Status: BackupRunStatus(backup.Status.Phase), ErrorMessage: backup.Status.Error,
		StartTime: timeOrZero(backup.Status.StartedAt), EndTime: timeOrZero(backup.Status.StoppedAt),
	}
	run.Ready = run.Status == sql.BackupSuccessful || run.Status == sql.BackupFailed
	if run.Status == sql.BackupFailed {
		run.Failure = backup.Status.Error
	}
	return run
}
