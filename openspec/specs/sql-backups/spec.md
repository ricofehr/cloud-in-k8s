# sql-backups Specification

## Purpose
Lets callers back up Cloud SQL instances, restore them and clone them to a point in time through
the Cloud SQL Admin API, as `gcloud sql backups` and the google provider's backup settings do.

## Requirements

### Requirement: Automated backups
With `settings.backupConfiguration.enabled` true, an instance SHALL be backed up every day in
the hour starting at `startTime` (UTC), keeping the newest `backupRetentionSettings.retainedBackups`
automated backups (default 7). On an installation without a backup store, enabling backups SHALL
be refused with HTTP 400.

#### Scenario: Daily backup
- **WHEN** an instance has backups enabled with `startTime` `03:00`
- **THEN** a backup run of type `AUTOMATED` is taken between 03:00 and 04:00 UTC and ends with
  status `SUCCESSFUL`

#### Scenario: No backup store
- **WHEN** a caller enables backups on an installation that configures no backup store
- **THEN** the call is answered HTTP 400 with status `INVALID_ARGUMENT`

### Requirement: Point-in-time recovery
With `backupConfiguration.pointInTimeRecoveryEnabled` true, which needs backups enabled, the
instance SHALL archive its write-ahead log continuously, keeping
`transactionLogRetentionDays` days (default 7, at most 7), so that it can be cloned to any time
between its oldest retained backup and the last archived transaction.

#### Scenario: Point-in-time recovery without backups
- **WHEN** a caller turns on point-in-time recovery with backups disabled
- **THEN** the call is answered HTTP 400

#### Scenario: Backups turned off by a patch
- **WHEN** a caller patches `backupConfiguration.enabled` to false on an instance with
  point-in-time recovery on, without mentioning recovery
- **THEN** the patch is accepted and the instance reports recovery off

### Requirement: Backup runs
The API SHALL let callers list, get, insert and delete the backup runs of an instance below
`/sql/v1beta4/projects/{project}/instances/{instance}/backupRuns`. Insert SHALL take an
`ON_DEMAND` backup and return an operation `BACKUP_VOLUME`. A run SHALL report its numeric `id`,
`type`, `status` (`ENQUEUED`, `RUNNING`, `SUCCESSFUL`, `FAILED`), `startTime` and `endTime`.
Deleting a run SHALL remove it from the list.

#### Scenario: On-demand backup
- **WHEN** a caller inserts a backup run and waits for its operation
- **THEN** the list holds a run of type `ON_DEMAND` with status `SUCCESSFUL`

#### Scenario: Delete a run
- **WHEN** a caller deletes a successful backup run
- **THEN** the run is no longer listed and can no longer be restored

### Requirement: Restore a backup
`instances.restoreBackup` SHALL replace all the data of the target instance with that of a
successful backup run of an instance of the same project and version, keeping the target's
name, addresses, settings and the users created through the API, and SHALL return an operation
`RESTORE_VOLUME`. A target with an older or newer major version SHALL be refused with HTTP 400.

#### Scenario: Restore over changed data
- **WHEN** a caller takes a backup, deletes a table, then restores the backup onto the instance
- **THEN** after the operation is `DONE` the table is back, and the instance's addresses are
  unchanged

### Requirement: Clone to a point in time
`instances.clone` SHALL create the instance `cloneContext.destinationInstanceName` from the
source's backups and write-ahead log, as the source was at `cloneContext.pointInTime`, or, when
no time is given, from a backup the clone takes first. It needs the backup store. The clone
SHALL take the source's settings, addresses of its own, and SHALL count toward the instance quota.
It SHALL hold the users of the source, with their passwords, and none that the source deleted.

#### Scenario: Clone before a mistake
- **WHEN** a caller deletes a table at time T, then clones the instance with `pointInTime` one
  minute before T
- **THEN** the clone is `RUNNABLE` and holds the table, and the source still does not

#### Scenario: Users of the clone
- **WHEN** a caller clones an instance that has user `app`, and had user `old` that was deleted
- **THEN** the list of users of the clone holds `app`, and logging in as `old` fails

#### Scenario: Time outside the recovery window
- **WHEN** a caller clones with a `pointInTime` older than the oldest retained backup
- **THEN** the operation ends with an error, and no clone is left

#### Scenario: Time before a restore
- **WHEN** a caller clones with a `pointInTime` before the restore of the source, whose history
  starts at it
- **THEN** the operation ends with an error, and no clone is left

#### Scenario: Source without point-in-time recovery
- **WHEN** a caller clones with a `pointInTime` an instance that has point-in-time recovery off
- **THEN** the call is answered HTTP 400

### Requirement: Backups are kept apart per instance
Each instance SHALL write its backups and archived log under a location of its own in the
backup store, the store's credentials SHALL be reachable by no database user, and a restore or
clone SHALL read only the backups of an instance of the caller's project. An instance created
again under an earlier name SHALL list none of the earlier instance's backup runs.

#### Scenario: Backup of another project
- **WHEN** a caller restores onto its instance a backup run id of an instance of another project
- **THEN** the call is answered HTTP 404

#### Scenario: Instance created again under the same name
- **WHEN** an instance with backups is deleted and an instance of the same name is created
- **THEN** listing the backup runs of the new instance answers none of the earlier instance's
