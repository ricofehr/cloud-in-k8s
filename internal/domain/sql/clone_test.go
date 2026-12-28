package sql

import (
	"testing"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
)

func backedUpInstance() Instance {
	instance := testInstance()
	instance.UID = "source-uid"
	instance.Settings.BackupConfiguration = BackupConfiguration{
		Enabled: true, StartTime: "03:00", RetainedBackups: 7, PointInTimeRecoveryEnabled: true, TransactionLogRetentionDays: 7,
	}
	instance.Settings.UserLabels = map[string]string{"team": "data"}
	return instance
}

func TestPrepareClone(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	source := backedUpInstance()
	at := now.Add(-time.Hour)

	clone, err := PrepareClone(source, CloneRequest{Destination: "db2", PointInTime: at, AllocatedIPRange: "range-b"}, now)
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	if clone.Name != "db2" || clone.ProjectID != "demo-project" || clone.Region != source.Region ||
		clone.DatabaseVersion != source.DatabaseVersion || clone.UID != "" {
		t.Errorf("identity: %+v", clone)
	}
	if clone.Settings.Tier != source.Settings.Tier || clone.Settings.SettingsVersion != 1 ||
		clone.Settings.IPConfiguration.AllocatedIPRange != "range-b" || !clone.Settings.BackupConfiguration.Enabled {
		t.Errorf("settings: %+v", clone.Settings)
	}
	if want := (CloneSource{Instance: "db1", InstanceUID: "source-uid", PointInTime: at}); *clone.Clone != want {
		t.Errorf("clone source: %+v", *clone.Clone)
	}
	clone.Settings.UserLabels["team"] = "other"
	if source.Settings.UserLabels["team"] != "data" || source.Settings.IPConfiguration.AllocatedIPRange != "" {
		t.Errorf("the clone shares settings with its source: %+v", source.Settings)
	}

	if first, err := PrepareClone(source, CloneRequest{Destination: "db3"}, now); err != nil || !first.Clone.PointInTime.IsZero() {
		t.Errorf("clone from a first backup: %+v, %v", first.Clone, err)
	}
}

func TestPrepareCloneRefusals(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	noBackups := backedUpInstance()
	noBackups.Settings.BackupConfiguration = BackupConfiguration{}
	noRecovery := backedUpInstance()
	noRecovery.Settings.BackupConfiguration.PointInTimeRecoveryEnabled = false
	past := now.Add(-time.Hour)

	cases := map[string]struct {
		source  Instance
		request CloneRequest
		message string
	}{
		"bad name":               {backedUpInstance(), CloneRequest{Destination: "Db_2"}, "instance name"},
		"partial clone":          {backedUpInstance(), CloneRequest{Destination: "db2", DatabaseNames: []string{"app"}}, "databaseNames"},
		"source without backups": {noBackups, CloneRequest{Destination: "db2"}, "backups turned off"},
		"time without recovery":  {noRecovery, CloneRequest{Destination: "db2", PointInTime: past}, "point-in-time recovery"},
		"time in the future":     {backedUpInstance(), CloneRequest{Destination: "db2", PointInTime: now.Add(time.Minute)}, "future"},
	}
	for name, tc := range cases {
		_, err := PrepareClone(tc.source, tc.request, now)
		wantStatus(t, name, err, apierror.InvalidArgument)
		wantMessage(t, name, err, tc.message)
	}
	if _, err := PrepareClone(noRecovery, CloneRequest{Destination: "db2"}, now); err != nil {
		t.Errorf("a clone from a first backup does not need point-in-time recovery: %v", err)
	}
}
