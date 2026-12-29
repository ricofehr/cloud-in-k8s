# sql-users Specification

## Purpose
Lets callers manage the PostgreSQL users of a Cloud SQL instance and their passwords through the
Cloud SQL Admin API, as `gcloud sql users` and `google_sql_user` do.

## Requirements

### Requirement: User lifecycle
The API SHALL let callers list, get, insert, update and delete the users of an instance below
`/sql/v1beta4/projects/{project}/instances/{instance}/users`, update and delete naming the user
with the `name` query parameter, each mutation returning an operation. Users SHALL be of type
`BUILT_IN`; another type SHALL be refused with HTTP 400. The `host` field SHALL be ignored, as
Google ignores it for PostgreSQL.

#### Scenario: Create a user
- **WHEN** a caller inserts user `app` with password `<password>` and waits for the operation
- **THEN** the list holds `app` and `postgres`, and a client can log in as `app` with that password

#### Scenario: Change the password
- **WHEN** a caller updates user `app` with a new password
- **THEN** logging in with the new password succeeds and with the old one fails

#### Scenario: Delete a user
- **WHEN** a caller deletes user `app`
- **THEN** the operation ends `DONE` and logging in as `app` fails

#### Scenario: A deleted user stays deleted
- **WHEN** a caller deletes user `app`, then restores a backup taken before the deletion
- **THEN** logging in as `app` still fails, and the list holds no `app`

#### Scenario: Users on an instance that is not running
- **WHEN** a caller deletes a user of an instance whose activation policy is `NEVER`
- **THEN** the call is answered HTTP 400 because the instance is not running

#### Scenario: No login the API does not list
- **WHEN** an instance has just been created, with no user inserted
- **THEN** no PostgreSQL role other than the platform's own can log in, and inserting a user
  named `app` creates a role that logs in with its own password

#### Scenario: A name the platform uses
- **WHEN** a caller inserts, updates or deletes a user named `streaming_replica` or `cloudsqladmin`, in any case
- **THEN** the call is answered HTTP 400 saying the name is reserved

### Requirement: Users get administrative rights without superuser
Every user the API creates SHALL be a member of the role `cloudsqlsuperuser`, which can create
databases and roles and read and write all data, and no user reachable through the API SHALL be
a PostgreSQL superuser or able to run programs or read files on the server. Granting a role
those rights from inside PostgreSQL SHALL fail.

#### Scenario: Administer the instance
- **WHEN** user `app` created through the API creates a database and a role, and reads a table
  another user owns
- **THEN** all three succeed

#### Scenario: Run a program on the server
- **WHEN** user `app` runs `COPY t FROM PROGRAM 'id'`
- **THEN** PostgreSQL refuses it for lack of privilege

### Requirement: The postgres user cannot log in
The `postgres` user SHALL be listed among the users of every instance, and logging in as
`postgres` over the network SHALL fail. Setting its password, deleting it, or inserting an
instance with a `rootPassword` SHALL be refused with HTTP 400 saying that the platform gives
administrative rights to the users the caller creates instead.

#### Scenario: Root password
- **WHEN** a caller inserts an instance with `rootPassword` set
- **THEN** the call is answered HTTP 400 with status `INVALID_ARGUMENT` naming `rootPassword`

#### Scenario: Log in as postgres
- **WHEN** a client logs in as `postgres` on a running instance
- **THEN** the login fails

### Requirement: Passwords are not kept in clear
The platform SHALL keep only a salted SCRAM-SHA-256 verifier of a user's password, never the
password itself, and SHALL never return a password in an API answer.

#### Scenario: Read a user
- **WHEN** a caller gets user `app`
- **THEN** the answer has no `password` field

#### Scenario: Stored form
- **WHEN** an operator reads every object the platform stored for user `app`
- **THEN** none holds the password in clear
