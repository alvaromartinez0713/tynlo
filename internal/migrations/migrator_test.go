package migrations

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// write puts one fixture file into dir, so every case declares the files it
// needs and nothing else.
func write(t *testing.T, dir, name, body string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func TestDiscoverPairsFilesAndSortsByVersion(t *testing.T) {
	dir := t.TempDir()

	// Written out of order on purpose, so the order is Discover's and never the
	// order the filesystem happens to return.
	downTwo := "ALTER TABLE links DROP COLUMN expires_at;\n"
	upTwo := "ALTER TABLE links ADD COLUMN expires_at timestamptz;\n"
	upOne := "CREATE TABLE links ();\n"
	write(t, dir, "0002_add_expiry.up.sql", upTwo)
	write(t, dir, "0002_add_expiry.down.sql", downTwo)
	write(t, dir, "0001_create_links.up.sql", upOne)
	write(t, dir, "0001_create_links.down.sql", "DROP TABLE links;\n")
	// The real directory keeps this placeholder until the first pair lands, and
	// it must never be mistaken for a migration.
	write(t, dir, ".gitkeep", "")

	got, err := Discover(dir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}

	first, second := got[0], got[1]
	if first.Version != "0001" || first.Name != "create_links" {
		t.Errorf("first = %s_%s, want 0001_create_links", first.Version, first.Name)
	}
	if second.Version != "0002" || second.Name != "add_expiry" {
		t.Errorf("second = %s_%s, want 0002_add_expiry", second.Version, second.Name)
	}
	if want := filepath.Join(dir, "0001_create_links.up.sql"); first.UpPath != want {
		t.Errorf("first.UpPath = %q, want %q", first.UpPath, want)
	}
	if want := filepath.Join(dir, "0002_add_expiry.down.sql"); second.DownPath != want {
		t.Errorf("second.DownPath = %q, want %q", second.DownPath, want)
	}

	sum := sha256.Sum256([]byte(upOne))
	if want := hex.EncodeToString(sum[:]); first.Checksum != want {
		t.Errorf("first.Checksum = %q, want the sha256 of the up file %q", first.Checksum, want)
	}
	sum = sha256.Sum256([]byte(upTwo))
	if want := hex.EncodeToString(sum[:]); second.Checksum != want {
		t.Errorf("second.Checksum = %q, want %q", second.Checksum, want)
	}
}

func TestDiscoverRefusesBrokenFileSets(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "missing down file",
			files: map[string]string{"0001_create_links.up.sql": "CREATE TABLE links ();\n"},
			want:  "no down file",
		},
		{
			name:  "missing up file",
			files: map[string]string{"0001_create_links.down.sql": "DROP TABLE links;\n"},
			want:  "no up file",
		},
		{
			name: "duplicate version",
			files: map[string]string{
				"0001_create_links.up.sql":   "CREATE TABLE links ();\n",
				"0001_create_links.down.sql": "DROP TABLE links;\n",
				"0001_other_change.up.sql":   "SELECT 1;\n",
				"0001_other_change.down.sql": "SELECT 1;\n",
			},
			want: "0001",
		},
		{
			name:  "name outside the pattern, hyphen in the slug",
			files: map[string]string{"0001_create-links.up.sql": "SELECT 1;\n"},
			want:  "does not match",
		},
		{
			name:  "name outside the pattern, no version prefix",
			files: map[string]string{"create_links.up.sql": "SELECT 1;\n"},
			want:  "does not match",
		},
		{
			name:  "not a SQL file at all",
			files: map[string]string{"README.md": "notes\n"},
			want:  "is not a migration file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range tt.files {
				write(t, dir, name, body)
			}

			got, err := Discover(dir)
			if err == nil {
				t.Fatalf("Discover returned %d migrations and no error, want a refusal", len(got))
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to contain %q", err, tt.want)
			}
		})
	}
}
