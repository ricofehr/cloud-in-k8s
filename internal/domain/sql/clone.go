package sql

import (
	"maps"
	"slices"
	"time"

	"github.com/ricofehr/cloud-in-k8s/internal/domain/apierror"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
)

// CloneRequest is what an instances.clone call asks for.
type CloneRequest struct {
	// Destination names the new instance.
	Destination string
	// PointInTime is the time of the source's data the clone starts from; zero asks for the
	// data as of a backup the clone takes first.
	PointInTime time.Time
	// AllocatedIPRange names the reserved range the clone's private block comes from; the
	// source's when empty.
	AllocatedIPRange string
	// DatabaseNames asks for a partial clone, which the platform refuses.
	DatabaseNames []string
}

// PrepareClone checks a clone of an instance and builds the instance it creates: the source's
// version, region and settings, from settings version 1. now is the time the request is made at.
func PrepareClone(source Instance, request CloneRequest, now time.Time) (Instance, error) {
	if err := ValidateInstanceName(request.Destination); err != nil {
		return Instance{}, err
	}
	if len(request.DatabaseNames) > 0 {
		return Instance{}, apierror.New(apierror.InvalidArgument, "databaseNames is not supported: an instance is cloned whole")
	}
	if err := checkCloneable(source, request.PointInTime, now); err != nil {
		return Instance{}, err
	}
	settings := source.Settings
	settings.DatabaseFlags = slices.Clone(settings.DatabaseFlags)
	settings.UserLabels = maps.Clone(settings.UserLabels)
	settings.IPConfiguration.AuthorizedNetworks = slices.Clone(settings.IPConfiguration.AuthorizedNetworks)
	settings.SettingsVersion = 1
	if request.AllocatedIPRange != "" {
		settings.IPConfiguration.AllocatedIPRange = request.AllocatedIPRange
	}
	return Instance{
		Meta:            compute.Meta{ProjectID: source.ProjectID, Name: request.Destination},
		Region:          source.Region,
		DatabaseVersion: source.DatabaseVersion,
		Settings:        settings,
		Clone:           &CloneSource{Instance: source.Name, InstanceUID: source.UID, PointInTime: request.PointInTime},
	}, nil
}

func checkCloneable(source Instance, pointInTime, now time.Time) error {
	backups := source.Settings.BackupConfiguration
	switch {
	case !backups.Enabled:
		return apierror.New(apierror.InvalidArgument,
			"the instance %s has backups turned off: a clone is made from its backups", source.Name)
	case pointInTime.IsZero():
		return nil
	case !backups.PointInTimeRecoveryEnabled:
		return apierror.New(apierror.InvalidArgument,
			"the instance %s has point-in-time recovery turned off: set settings.backupConfiguration.pointInTimeRecoveryEnabled to clone to a time",
			source.Name)
	case pointInTime.After(now):
		return apierror.New(apierror.InvalidArgument, "pointInTime %s is in the future", pointInTime.Format(time.RFC3339))
	}
	return nil
}
