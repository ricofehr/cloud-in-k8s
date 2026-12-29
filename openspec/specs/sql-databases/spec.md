# sql-databases Specification

## Purpose
Lets callers create and manage the PostgreSQL databases of a Cloud SQL instance through the
Cloud SQL Admin API, as `gcloud sql databases` and `google_sql_database` do.

## Requirements

### Requirement: Database lifecycle
The API SHALL let callers insert, get, list, patch, update and delete the databases of an
instance below `/sql/v1beta4/projects/{project}/instances/{instance}/databases`, each mutation
returning an operation. A database SHALL exist in PostgreSQL once its operation is `DONE`, and
the list SHALL include the `postgres` database.

#### Scenario: Create a database
- **WHEN** a caller inserts database `app` in a running instance and waits for the operation
- **THEN** listing the databases answers `app` and `postgres`, and a client can connect to `app`

#### Scenario: Delete a database
- **WHEN** a caller deletes database `app`
- **THEN** the operation ends `DONE` and the database no longer exists in PostgreSQL

#### Scenario: Instance stopped
- **WHEN** a caller inserts a database in an instance whose activation policy is `NEVER`
- **THEN** the call is answered HTTP 400 because the instance is not running

#### Scenario: Delete on a stopped instance
- **WHEN** a caller deletes a database of an instance whose activation policy is `NEVER`
- **THEN** the call is answered HTTP 400 because the instance is not running

### Requirement: Database character set and collation
A database SHALL be created with `charset` `UTF8`, the default, and the `collation` given, by
default `en_US.UTF8`. Another character set SHALL be refused with HTTP 400, and the character
set and collation of an existing database SHALL NOT change.

#### Scenario: Defaults
- **WHEN** a caller inserts a database without `charset` or `collation`
- **THEN** getting it answers `charset` `UTF8` and `collation` `en_US.UTF8`

#### Scenario: Other character set
- **WHEN** a caller inserts a database with `charset` `LATIN1`
- **THEN** the call is answered HTTP 400 naming the character set

### Requirement: Built-in databases are kept
Deleting the `postgres`, `template0` or `template1` database SHALL be refused with HTTP 400.

#### Scenario: Delete postgres
- **WHEN** a caller deletes database `postgres`
- **THEN** the call is answered HTTP 400 and the database still exists
