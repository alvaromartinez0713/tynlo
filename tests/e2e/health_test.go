package e2e

import "testing"

// TestLivez proves GET /livez answers 200 with the one envelope of §4 and
// nothing else: the process answered, so it is alive, and the route never
// reaches the database.
func TestLivez(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	resp := get(t, "/livez")
	resp.requireContentType(t, jsonContentType)

	if resp.status != 200 {
		t.Fatalf("status = %d, want 200 (body: %s)", resp.status, resp.body)
	}
	if got, want := string(resp.body), `{"data":{"status":"ok"}}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

// TestReadyz proves GET /readyz answers 200 with its envelope while the pool
// pings and the instance is not draining.
func TestReadyz(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	resp := get(t, "/readyz")
	resp.requireContentType(t, jsonContentType)

	if resp.status != 200 {
		t.Fatalf("status = %d, want 200 (body: %s)", resp.status, resp.body)
	}
	if got, want := string(resp.body), `{"data":{"status":"ready","db":"ok"}}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

// TestHealthz proves GET /healthz answers 200 with its envelope, which is the
// route the README walkthrough curls.
func TestHealthz(t *testing.T) {
	requireDatabase(t)
	truncate(t)

	resp := get(t, "/healthz")
	resp.requireContentType(t, jsonContentType)

	if resp.status != 200 {
		t.Fatalf("status = %d, want 200 (body: %s)", resp.status, resp.body)
	}
	if got, want := string(resp.body), `{"data":{"status":"ok","db":"ok"}}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}
