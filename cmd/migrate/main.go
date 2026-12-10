// Command migrate is the CLI of the migration tool.
//
// It exposes up, down, status, validate, force and version over
// internal/migrations, connects as tynlo_owner through
// TYNLO_MIGRATE_DATABASE_URL, and is never on the boot path of the service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/alvaromartinez0713/tynlo/internal/migrations"
	"github.com/alvaromartinez0713/tynlo/internal/platform/config"
)

// migrationsDir is where the paired files live, relative to the repository root
// the make targets run from.
const migrationsDir = "db/migrations"

// usageText is printed when no subcommand or an unknown one arrives.
const usageText = `usage: migrate <subcommand>

subcommands:
  up                                  apply every pending migration
  down [--to <version>] [-n <steps>] [--yes]
                                      print the plan and reverse migrations
  status                              print applied, pending and dirty versions
  validate                            check every applied file against its checksum
  force <version> --yes               mark a hand-repaired version applied and clean
  version                             print the tool version and the schema version

The connection string is read from TYNLO_MIGRATE_DATABASE_URL, the owner role.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches one subcommand and returns the exit code: 0 on success, 1 on
// any failure, including a plan the caller did not confirm.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		reportf(stderr, "%s", usageText)

		return 1
	}

	command, rest := args[0], args[1:]

	switch command {
	case "up", "status", "validate", "version", "down", "force":
	default:
		reportf(stderr, "migrate: %q is not a subcommand\n\n%s", command, usageText)

		return 1
	}

	ctx := context.Background()

	connString, err := config.MigrateDatabaseURL(os.LookupEnv)
	if err != nil {
		reportf(stderr, "migrate: %v\n", err)

		return 1
	}

	conn, err := pgx.Connect(ctx, connString)
	if err != nil {
		reportf(stderr, "migrate: cannot connect as tynlo_owner: %v\n", err)

		return 1
	}
	defer func() {
		if closeErr := conn.Close(ctx); closeErr != nil {
			reportf(stderr, "migrate: close the connection: %v\n", closeErr)
		}
	}()

	tool := migrations.New(conn, migrationsDir, stdout)

	switch command {
	case "up":
		err = noArguments("up", rest)
		if err == nil {
			err = tool.Up(ctx)
		}

	case "status":
		err = noArguments("status", rest)
		if err == nil {
			err = tool.Status(ctx)
		}

	case "validate":
		err = noArguments("validate", rest)
		if err == nil {
			err = tool.Validate(ctx)
		}

	case "version":
		err = noArguments("version", rest)
		if err == nil {
			err = printVersion(ctx, tool, stdout)
		}

	case "down":
		err = down(ctx, tool, rest, stdout, stderr)

	case "force":
		err = force(ctx, tool, rest, stdout, stderr)
	}

	if err != nil {
		reportf(stderr, "migrate: %v\n", err)

		return 1
	}

	return 0
}

// down prints the plan and, only with --yes, executes it. Without the flag it
// exits 1 with the plan printed, so the guard is against the accident and never
// a veto by environment.
func down(ctx context.Context, tool *migrations.Migrator, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("down", flag.ContinueOnError)
	flags.SetOutput(stderr)
	to := flags.String("to", "", "reverse down to this version, exclusive")
	steps := flags.Int("n", 0, "reverse this many versions, newest first (default 1)")
	yes := flags.Bool("yes", false, "execute the printed plan")
	flags.Usage = func() {
		reportf(stderr, "usage: migrate down [--to <version>] [-n <steps>] [--yes]\n")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("down takes no positional arguments, got %q", flags.Args())
	}

	plan, err := tool.Plan(ctx, *to, *steps)
	if err != nil {
		return err
	}
	if !*yes {
		if err := migrations.PrintPlan(stdout, plan); err != nil {
			return err
		}
		if len(plan) == 0 {
			return nil
		}

		return errors.New("down: nothing was reversed; add --yes to execute this plan")
	}

	return tool.Down(ctx, *to, *steps, stdout)
}

// force marks a hand-repaired version applied and clean. It demands --yes
// because it is a promise the tool verifies none of, and prints the warning the
// human is answering.
func force(ctx context.Context, tool *migrations.Migrator, args []string, stdout, stderr io.Writer) error {
	// Go's flag package stops at the first positional argument, and the make target
	// writes `force <version> --yes`, so the version and the flags are separated
	// here instead of by the parser. Only --yes is a flag of this subcommand, so a
	// token that is not one is the version.
	var (
		version  string
		flagArgs []string
	)
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)

			continue
		}
		if version != "" {
			return fmt.Errorf("force takes exactly one version, got %q", args)
		}
		version = arg
	}

	flags := flag.NewFlagSet("force", flag.ContinueOnError)
	flags.SetOutput(stderr)
	yes := flags.Bool("yes", false, "confirm that the database was repaired by hand")
	flags.Usage = func() {
		reportf(stderr, "usage: migrate force <version> --yes\n")
		flags.PrintDefaults()
	}
	if err := flags.Parse(flagArgs); err != nil {
		return err
	}
	if version == "" {
		return fmt.Errorf("force takes exactly one version, for example `migrate force 0001 --yes`")
	}
	if !*yes {
		return fmt.Errorf("force %s: nothing was written; add --yes after repairing the database by hand", version)
	}

	reportf(stderr, "migrate: forcing %s marks it applied and clean without checking the schema; you are promising the database matches %s\n", version, migrationsDir)

	return tool.Force(ctx, version)
}

// printVersion writes the tool's version and the schema version it finds.
func printVersion(ctx context.Context, tool *migrations.Migrator, stdout io.Writer) error {
	schemaVersion, err := tool.Version(ctx)
	if err != nil {
		return err
	}
	if schemaVersion == "" {
		schemaVersion = "none"
	}
	if _, err := fmt.Fprintf(stdout, "migrate %s\nschema version: %s\n", migrations.ToolVersion, schemaVersion); err != nil {
		return fmt.Errorf("write the version: %w", err)
	}

	return nil
}

// noArguments refuses a trailing word, so a typo fails instead of being ignored.
func noArguments(command string, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%s takes no arguments, got %q", command, args)
	}

	return nil
}

// reportf writes one diagnostic line. The caller already returns the exit code
// that reports the failure, so a stream that refuses the line leaves nothing
// else to signal.
func reportf(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return
	}
}
