package apptest

import (
	"github.com/ricofehr/cloud-in-k8s/internal/domain/compute"
	"github.com/ricofehr/cloud-in-k8s/internal/domain/sql"
)

// NewSQLInstanceStore returns an empty store of Cloud SQL instances.
func NewSQLInstanceStore() *ComputeStore[sql.Instance] {
	return &ComputeStore[sql.Instance]{
		Meta: func(n *sql.Instance) *compute.Meta { return &n.Meta }, Region: func(sql.Instance) string { return "" }, Label: "instance",
	}
}

// NewSQLDatabaseStore returns an empty store of the databases of Cloud SQL instances.
func NewSQLDatabaseStore() *ComputeStore[sql.Database] {
	return &ComputeStore[sql.Database]{
		Meta: func(n *sql.Database) *compute.Meta { return &n.Meta }, Region: func(n sql.Database) string { return n.Instance }, Label: "database",
	}
}

// NewSQLUserStore returns an empty store of the users of Cloud SQL instances.
func NewSQLUserStore() *ComputeStore[sql.User] {
	return &ComputeStore[sql.User]{
		Meta: func(n *sql.User) *compute.Meta { return &n.Meta }, Region: func(n sql.User) string { return n.Instance }, Label: "user",
	}
}

// NewSQLBackupRunStore returns an empty store of the backup runs of Cloud SQL instances.
func NewSQLBackupRunStore() *ComputeStore[sql.BackupRun] {
	return &ComputeStore[sql.BackupRun]{
		Meta: func(n *sql.BackupRun) *compute.Meta { return &n.Meta }, Region: func(n sql.BackupRun) string { return n.Instance }, Label: "backup run",
	}
}
