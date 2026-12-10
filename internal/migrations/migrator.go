// Package migrations is the migration tool behind cmd/migrate.
//
// It discovers the pairs in db/migrations, holds an advisory lock for the whole
// run, records every applied file in schema_migrations with its checksum and
// its dirty flag, and offers up, down, status, validate, force and version over
// a single connection as the owner role. It never opens a pool, never imports
// the application's tree or its pool package, and the application never imports
// it.
package migrations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ToolVersion is the version of the tool itself, printed by `migrate version`
// beside the schema version it finds.
const ToolVersion = "0.1.0"

const (
	// advisoryLockKey is the fixed key of the session lock the tool holds for
	// the whole run, so two concurrent deploys serialise instead of colliding.
	advisoryLockKey = 4820193

	// noTransaction declares, as the first line of a file, that it cannot run
	// inside a transaction; CREATE INDEX CONCURRENTLY is the canonical case.
	noTransaction = "-- tynlo:no-transaction"

	// schemaMigrationsDDL is the tool's own state, created when absent. The
	// application never reads this table.
	schemaMigrationsDDL = `CREATE TABLE IF NOT EXISTS schema_migrations (
    version    text        PRIMARY KEY,
    checksum   text        NOT NULL,
    applied_at timestamptz NOT NULL DEFAULT now(),
    dirty      boolean     NOT NULL DEFAULT false
)`

	// recordApplied writes the row of a transactional file, inside its
	// transaction: a rollback takes the row with it.
	recordApplied = `INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)`

	// recordDirty writes the row of a file that declared no transaction before
	// its statements run, so a failure leaves it dirty and every later up
	// refuses.
	recordDirty = `INSERT INTO schema_migrations (version, checksum, dirty) VALUES ($1, $2, true)`

	markClean = `UPDATE schema_migrations SET dirty = false WHERE version = $1`

	// markDirty flags a declared file before its statements run, so a failure
	// leaves a row every later up refuses.
	markDirty = `UPDATE schema_migrations SET dirty = true WHERE version = $1`

	forget = `DELETE FROM schema_migrations WHERE version = $1`
)

// filePattern is the only accepted file name: a four-digit version, a
// snake_case slug, and the direction.
var filePattern = regexp.MustCompile(`^([0-9]{4})_([a-z0-9_]+)\.(up|down)\.sql$`)

// DB is the single connection shape the tool needs.
//
// *pgx.Conn satisfies it. The tool never opens a pool: a migration run lasts
// seconds and needs one connection, and a pool would compete for
// max_connections with the replicas that are serving traffic.
type DB interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, arguments ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, arguments ...any) pgx.Row
}

// Migration is one paired up and down file.
type Migration struct {
	// Version is the four-digit prefix, the value schema_migrations stores.
	Version string

	// Name is the slug after the version, without the direction or extension.
	Name string

	// UpPath and DownPath are the two files, joined with the directory the
	// pair was discovered in.
	UpPath   string
	DownPath string

	// Checksum is the hex sha256 of the up file, recorded when the file is
	// applied and re-checked by Validate.
	Checksum string
}

// Discover pairs the files of dir by version and returns them in file-name
// order.
//
// It refuses a duplicate version, a pair with one file missing, and any name
// outside NNNN_name.up.sql or NNNN_name.down.sql, so a mistake in the directory
// is a refusal instead of a silently skipped file. Dotfiles such as .gitkeep are
// ignored.
func Discover(dir string) ([]Migration, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read the migrations directory: %w", err)
	}

	type pair struct {
		slug string
		up   string
		down string
	}

	pairs := make(map[string]*pair)
	var versions []string

	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}

		name := entry.Name()
		match := filePattern.FindStringSubmatch(name)
		if match == nil {
			if strings.HasSuffix(name, ".sql") {
				return nil, fmt.Errorf("%s: %q does not match NNNN_name.up.sql or NNNN_name.down.sql", dir, name)
			}

			return nil, fmt.Errorf("%s: %q is not a migration file: only NNNN_name.up.sql and NNNN_name.down.sql belong here", dir, name)
		}

		version, slug, direction := match[1], match[2], match[3]
		found, ok := pairs[version]
		if !ok {
			found = &pair{slug: slug}
			pairs[version] = found
			versions = append(versions, version)
		}
		if found.slug != slug {
			return nil, fmt.Errorf("%s: version %s is used by both %s and %s: one version names one migration", dir, version, found.slug, slug)
		}

		switch direction {
		case "up":
			if found.up != "" {
				return nil, fmt.Errorf("%s: duplicate version %s: %s and %s both apply it", dir, version, found.up, name)
			}
			found.up = name
		case "down":
			if found.down != "" {
				return nil, fmt.Errorf("%s: duplicate version %s: %s and %s both reverse it", dir, version, found.down, name)
			}
			found.down = name
		}
	}

	sort.Strings(versions)

	discovered := make([]Migration, 0, len(versions))
	for _, version := range versions {
		found := pairs[version]
		if found.up == "" {
			return nil, fmt.Errorf("%s: version %s has %s but no up file", dir, version, found.down)
		}
		if found.down == "" {
			return nil, fmt.Errorf("%s: version %s has %s but no down file", dir, version, found.up)
		}

		upPath := filepath.Join(dir, found.up)
		body, err := os.ReadFile(upPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", upPath, err)
		}
		sum := sha256.Sum256(body)

		discovered = append(discovered, Migration{
			Version:  version,
			Name:     found.slug,
			UpPath:   upPath,
			DownPath: filepath.Join(dir, found.down),
			Checksum: hex.EncodeToString(sum[:]),
		})
	}

	return discovered, nil
}

// Migrator runs the tool over one connection and one directory.
type Migrator struct {
	db  DB
	dir string
	out io.Writer
}

// New returns a Migrator that reads the pairs of dir and writes its reports to
// out.
func New(db DB, dir string, out io.Writer) *Migrator {
	if out == nil {
		out = io.Discard
	}

	return &Migrator{db: db, dir: dir, out: out}
}

// Up applies every pending file in file-name order and reports each one it
// applied.
//
// The whole run holds the advisory lock. A transactional file runs together
// with the row that records it, so a failure records nothing. A file whose
// first line is the marker runs outside a transaction: its row is written
// first with dirty = true and marked clean only on success, so a failure leaves
// a dirty row and every later Up refuses until a human repairs the database and
// runs Force.
func (m *Migrator) Up(ctx context.Context) (err error) {
	if err = m.lock(ctx); err != nil {
		return err
	}
	defer func() {
		if unlockErr := m.unlock(ctx); unlockErr != nil {
			err = errors.Join(err, unlockErr)
		}
	}()

	discovered, err := Discover(m.dir)
	if err != nil {
		return err
	}
	if err := m.ensureSchemaMigrations(ctx); err != nil {
		return err
	}
	applied, err := m.applied(ctx)
	if err != nil {
		return err
	}

	if dirty := dirtyVersions(applied); len(dirty) > 0 {
		return fmt.Errorf("version %s is dirty: a file that declared %s did not finish, the schema may be half applied, and this run refuses to advance past it; inspect the database, repair it by hand, then run `migrate force %s --yes`",
			strings.Join(dirty, ", "), noTransaction, dirty[0])
	}

	pending := 0
	for _, migration := range discovered {
		if _, ok := applied[migration.Version]; ok {
			continue
		}
		pending++

		if err := m.applyUp(ctx, migration); err != nil {
			return fmt.Errorf("apply %s_%s: %w", migration.Version, migration.Name, err)
		}
		if err := m.printf("applied %s_%s\n", migration.Version, migration.Name); err != nil {
			return err
		}
	}

	if pending == 0 {
		return m.printf("no pending migrations\n")
	}

	return nil
}

// Plan returns the migrations Down would reverse, newest first, and refuses a
// dirty one: reverting over a state the tool cannot read is how a schema
// becomes unreadable.
//
// to names a version to reverse down to, exclusive; steps counts how many of
// the last applied files to reverse, and 1 applies when neither is given.
func (m *Migrator) Plan(ctx context.Context, to string, steps int) ([]Migration, error) {
	if to != "" && steps > 0 {
		return nil, errors.New("down: choose either --to <version> or -n <steps>, not both")
	}
	if steps < 0 {
		return nil, fmt.Errorf("down: -n %d is negative", steps)
	}
	if to == "" && steps == 0 {
		steps = 1
	}

	discovered, err := Discover(m.dir)
	if err != nil {
		return nil, err
	}
	byVersion := make(map[string]Migration, len(discovered))
	for _, migration := range discovered {
		byVersion[migration.Version] = migration
	}
	if to != "" {
		if _, ok := byVersion[to]; !ok {
			return nil, fmt.Errorf("down: version %q is not one of the files in %s", to, m.dir)
		}
	}

	applied, err := m.applied(ctx)
	if err != nil {
		return nil, err
	}
	versions := make([]string, 0, len(applied))
	for version := range applied {
		versions = append(versions, version)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(versions)))

	if dirty := dirtyVersions(applied); len(dirty) > 0 {
		return nil, fmt.Errorf("version %s is dirty: repair the database by hand and run `migrate force %s --yes` before reversing anything", strings.Join(dirty, ", "), dirty[0])
	}

	plan := make([]Migration, 0, len(versions))
	for _, version := range versions {
		if to != "" && version <= to {
			break
		}
		migration, ok := byVersion[version]
		if !ok {
			return nil, fmt.Errorf("version %s is applied but has no file in %s", version, m.dir)
		}
		plan = append(plan, migration)
		if to == "" && len(plan) == steps {
			break
		}
	}

	return plan, nil
}

// PrintPlan writes the down files of a plan, in execution order, so an operator
// reads exactly the statements about to run before answering --yes.
func PrintPlan(w io.Writer, plan []Migration) error {
	var report strings.Builder

	if len(plan) == 0 {
		report.WriteString("nothing to reverse\n")
	} else {
		report.WriteString("plan: reverse " + strconv.Itoa(len(plan)) + " migration(s), newest first\n")
		report.WriteString("schema rollback only: rows a statement drops are not restored, that is pg_restore\n")
	}

	for _, migration := range plan {
		report.WriteString("  down " + migration.Version + "_" + migration.Name + "\n")

		body, err := os.ReadFile(migration.DownPath)
		if err != nil {
			return fmt.Errorf("read %s: %w", migration.DownPath, err)
		}
		for _, line := range strings.Split(strings.TrimRight(string(body), "\n"), "\n") {
			report.WriteString("    " + line + "\n")
		}
	}

	if _, err := io.WriteString(w, report.String()); err != nil {
		return fmt.Errorf("write the plan: %w", err)
	}

	return nil
}

// Down prints the plan it is about to execute to out and then reverses it,
// newest first.
//
// It is available in every environment, because a migration that breaks
// production has to be reversible, and it reverses schema statements only: the
// rows a statement destroyed come back from pg_restore, never from here.
func (m *Migrator) Down(ctx context.Context, to string, steps int, out io.Writer) (err error) {
	if err = m.lock(ctx); err != nil {
		return err
	}
	defer func() {
		if unlockErr := m.unlock(ctx); unlockErr != nil {
			err = errors.Join(err, unlockErr)
		}
	}()

	plan, err := m.Plan(ctx, to, steps)
	if err != nil {
		return err
	}
	if err := PrintPlan(out, plan); err != nil {
		return err
	}
	if len(plan) == 0 {
		return nil
	}

	for _, migration := range plan {
		if err := m.applyDown(ctx, migration); err != nil {
			return fmt.Errorf("reverse %s_%s: %w", migration.Version, migration.Name, err)
		}
		if err := m.printf("reversed %s_%s\n", migration.Version, migration.Name); err != nil {
			return err
		}
	}

	return nil
}

// Status prints every discovered version, marking the applied ones with their
// timestamp and checksum, the dirty ones as dirty, and the rest as pending.
func (m *Migrator) Status(ctx context.Context) error {
	discovered, err := Discover(m.dir)
	if err != nil {
		return err
	}
	applied, err := m.applied(ctx)
	if err != nil {
		return err
	}

	written := make(map[string]bool, len(applied))
	for _, migration := range discovered {
		written[migration.Version] = true

		row, ok := applied[migration.Version]
		if !ok {
			if err := m.printf("pending %s_%s\n", migration.Version, migration.Name); err != nil {
				return err
			}

			continue
		}

		line := fmt.Sprintf("applied %s_%s  applied_at=%s  checksum=%s",
			migration.Version, migration.Name, row.appliedAt.UTC().Format(time.RFC3339), row.checksum)
		if row.dirty {
			line += "  dirty"
		}
		if err := m.printf("%s\n", line); err != nil {
			return err
		}
	}

	versions := make([]string, 0, len(applied))
	for version := range applied {
		if !written[version] {
			versions = append(versions, version)
		}
	}
	sort.Strings(versions)
	for _, version := range versions {
		row := applied[version]
		line := fmt.Sprintf("applied %s  applied_at=%s  checksum=%s  no file in %s",
			version, row.appliedAt.UTC().Format(time.RFC3339), row.checksum, m.dir)
		if row.dirty {
			line += "  dirty"
		}
		if err := m.printf("%s\n", line); err != nil {
			return err
		}
	}

	if len(applied) == 0 {
		return m.printf("no migrations applied\n")
	}

	return nil
}

// Validate recomputes the sha256 of every applied file and fails when one was
// edited after it was applied: the repository and the real schema would then
// disagree.
func (m *Migrator) Validate(ctx context.Context) error {
	discovered, err := Discover(m.dir)
	if err != nil {
		return err
	}
	byVersion := make(map[string]Migration, len(discovered))
	for _, migration := range discovered {
		byVersion[migration.Version] = migration
	}

	applied, err := m.applied(ctx)
	if err != nil {
		return err
	}

	versions := make([]string, 0, len(applied))
	for version := range applied {
		versions = append(versions, version)
	}
	sort.Strings(versions)

	var problems []string
	for _, version := range versions {
		row := applied[version]
		migration, ok := byVersion[version]
		if !ok {
			problems = append(problems, fmt.Sprintf("version %s is applied but has no file in %s", version, m.dir))

			continue
		}
		if migration.Checksum != row.checksum {
			problems = append(problems, fmt.Sprintf("version %s_%s was edited after it was applied: recorded checksum %s, current checksum %s",
				version, migration.Name, row.checksum, migration.Checksum))

			continue
		}
		if err := m.printf("ok %s_%s  checksum=%s\n", version, migration.Name, row.checksum); err != nil {
			return err
		}
	}

	if len(problems) > 0 {
		for _, problem := range problems {
			if err := m.printf("%s\n", problem); err != nil {
				return err
			}
		}

		return fmt.Errorf("validate: %d applied migration(s) disagree with %s", len(problems), m.dir)
	}

	return m.printf("every applied migration matches its file\n")
}

// Force marks version applied and clean, for a human who repaired the database
// by hand after a failed file left it dirty.
//
// It verifies none of what it promises; it exists because the alternative — a
// database stuck in a state nobody can advance — is worse.
func (m *Migrator) Force(ctx context.Context, version string) error {
	discovered, err := Discover(m.dir)
	if err != nil {
		return err
	}

	var found *Migration
	for i, migration := range discovered {
		if migration.Version == version {
			found = &discovered[i]

			break
		}
	}
	if found == nil {
		return fmt.Errorf("force: version %q is not one of the files in %s", version, m.dir)
	}

	if err := m.ensureSchemaMigrations(ctx); err != nil {
		return err
	}

	if _, err := m.db.Exec(ctx,
		`INSERT INTO schema_migrations (version, checksum, dirty) VALUES ($1, $2, false)
		 ON CONFLICT (version) DO UPDATE SET checksum = excluded.checksum, dirty = false`,
		found.Version, found.Checksum); err != nil {
		return fmt.Errorf("force %s: %w", version, err)
	}

	return m.printf("forced %s_%s: marked applied and clean\n", found.Version, found.Name)
}

// Version returns the highest applied version, or the empty string when the
// database carries none.
func (m *Migrator) Version(ctx context.Context) (string, error) {
	applied, err := m.applied(ctx)
	if err != nil {
		return "", err
	}

	versions := make([]string, 0, len(applied))
	for version := range applied {
		versions = append(versions, version)
	}
	if len(versions) == 0 {
		return "", nil
	}
	sort.Strings(versions)

	return versions[len(versions)-1], nil
}

// appliedMigration is one row of schema_migrations.
type appliedMigration struct {
	checksum  string
	appliedAt time.Time
	dirty     bool
}

// applied reads the rows of schema_migrations, treating a missing table as an
// empty history: status, validate and version must work before the first up.
func (m *Migrator) applied(ctx context.Context) (map[string]appliedMigration, error) {
	exists, err := m.schemaMigrationsExists(ctx)
	if err != nil {
		return nil, err
	}
	rows := make(map[string]appliedMigration)
	if !exists {
		return rows, nil
	}

	result, err := m.db.Query(ctx, `SELECT version, checksum, applied_at, dirty FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	defer result.Close()

	for result.Next() {
		var (
			version string
			row     appliedMigration
		)
		if err := result.Scan(&version, &row.checksum, &row.appliedAt, &row.dirty); err != nil {
			return nil, fmt.Errorf("read schema_migrations: %w", err)
		}
		rows[version] = row
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}

	return rows, nil
}

// schemaMigrationsExists reports whether the tool's table is already there.
func (m *Migrator) schemaMigrationsExists(ctx context.Context) (bool, error) {
	var exists bool
	if err := m.db.QueryRow(ctx, `SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		return false, fmt.Errorf("look for schema_migrations: %w", err)
	}

	return exists, nil
}

// ensureSchemaMigrations creates the tool's table when it is absent.
func (m *Migrator) ensureSchemaMigrations(ctx context.Context) error {
	if _, err := m.db.Exec(ctx, schemaMigrationsDDL); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	return nil
}

// applyUp applies one pending file, in one transaction with its row unless the
// file declared no transaction.
func (m *Migrator) applyUp(ctx context.Context, migration Migration) error {
	body, err := os.ReadFile(migration.UpPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", migration.UpPath, err)
	}

	if !declaresNoTransaction(body) {
		return m.inTransaction(ctx, func(ctx context.Context) error {
			if err := m.execFile(ctx, body); err != nil {
				return err
			}
			_, err := m.db.Exec(ctx, recordApplied, migration.Version, migration.Checksum)

			return err
		})
	}

	if _, err := m.db.Exec(ctx, recordDirty, migration.Version, migration.Checksum); err != nil {
		return fmt.Errorf("record the file as dirty before running it: %w", err)
	}
	if err := m.execFile(ctx, body); err != nil {
		return fmt.Errorf("%w; version %s stays dirty: inspect the database, repair it by hand, then run `migrate force %s --yes`", err, migration.Version, migration.Version)
	}
	if _, err := m.db.Exec(ctx, markClean, migration.Version); err != nil {
		return fmt.Errorf("mark version %s clean: %w", migration.Version, err)
	}

	return nil
}

// applyDown reverses one applied file and removes its row, with the same
// transaction rule its up file declared.
func (m *Migrator) applyDown(ctx context.Context, migration Migration) error {
	body, err := os.ReadFile(migration.DownPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", migration.DownPath, err)
	}

	if !declaresNoTransaction(body) {
		return m.inTransaction(ctx, func(ctx context.Context) error {
			if err := m.execFile(ctx, body); err != nil {
				return err
			}
			_, err := m.db.Exec(ctx, forget, migration.Version)

			return err
		})
	}

	if _, err := m.db.Exec(ctx, markDirty, migration.Version); err != nil {
		return fmt.Errorf("mark version %s dirty before reversing it: %w", migration.Version, err)
	}
	if err := m.execFile(ctx, body); err != nil {
		return fmt.Errorf("%w; version %s stays dirty: inspect the database, repair it by hand, then run `migrate force %s --yes`", err, migration.Version, migration.Version)
	}
	if _, err := m.db.Exec(ctx, forget, migration.Version); err != nil {
		return fmt.Errorf("remove the row of version %s: %w", migration.Version, err)
	}

	return nil
}

// inTransaction runs fn between BEGIN and COMMIT, rolling back when it fails or
// panics. The connection is one pgx.Conn, so every statement here is on the same
// session, which is also what makes the advisory lock and the transaction
// meaningful.
func (m *Migrator) inTransaction(ctx context.Context, fn func(context.Context) error) (err error) {
	if _, err := m.db.Exec(ctx, "BEGIN"); err != nil {
		return fmt.Errorf("begin: %w", err)
	}

	committed := false
	defer func() {
		if committed {
			return
		}
		if _, rollbackErr := m.db.Exec(ctx, "ROLLBACK"); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("rollback: %w", rollbackErr))
		}
	}()

	if err := fn(ctx); err != nil {
		return err
	}
	if _, err := m.db.Exec(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	committed = true

	return nil
}

// execFile runs one migration file. The simple protocol carries the whole file
// in one round trip and lets it hold several statements, which the extended
// protocol refuses.
func (m *Migrator) execFile(ctx context.Context, body []byte) error {
	if _, err := m.db.Exec(ctx, string(body), pgx.QueryExecModeSimpleProtocol); err != nil {
		return err
	}

	return nil
}

// lock takes the advisory lock for the whole run, so two deploys serialise.
func (m *Migrator) lock(ctx context.Context) error {
	if _, err := m.db.Exec(ctx, "SELECT pg_advisory_lock($1)", advisoryLockKey); err != nil {
		return fmt.Errorf("take the advisory lock: %w", err)
	}

	return nil
}

// unlock releases the advisory lock at the end of the run.
func (m *Migrator) unlock(ctx context.Context) error {
	if _, err := m.db.Exec(ctx, "SELECT pg_advisory_unlock($1)", advisoryLockKey); err != nil {
		return fmt.Errorf("release the advisory lock: %w", err)
	}

	return nil
}

// printf writes one report line to the command's output.
func (m *Migrator) printf(format string, args ...any) error {
	if _, err := fmt.Fprintf(m.out, format, args...); err != nil {
		return fmt.Errorf("write the report: %w", err)
	}

	return nil
}

// declaresNoTransaction reports whether the file's first line is the marker.
func declaresNoTransaction(body []byte) bool {
	first, _, _ := strings.Cut(string(body), "\n")

	return strings.TrimSpace(first) == noTransaction
}

// dirtyVersions returns the dirty versions, sorted, so a refusal names them in
// a stable order.
func dirtyVersions(applied map[string]appliedMigration) []string {
	var dirty []string
	for version, row := range applied {
		if row.dirty {
			dirty = append(dirty, version)
		}
	}
	sort.Strings(dirty)

	return dirty
}
