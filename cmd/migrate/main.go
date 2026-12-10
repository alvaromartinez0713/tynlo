// Command migrate is the CLI of the migration tool.
//
// It exposes up, down, status, validate, force and version over
// internal/migrations, connects as tynlo_owner through
// TYNLO_MIGRATE_DATABASE_URL, and is never on the boot path of the service.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "not implemented yet")
	os.Exit(1)
}
