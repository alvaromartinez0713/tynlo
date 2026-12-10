// Package e2e proves the HTTP contracts of the links API end to end.
//
// It drives the real binary against a real PostgreSQL started by Docker
// Compose, so it needs TYNLO_TEST_DATABASE_URL and skips, naming that variable,
// when it is unset. Every row it asserts on was created by the API under test:
// the process is started as the serving role on the database that variable names,
// with the credential of TYNLO_DATABASE_URL, while the harness keeps the owner
// connection for its own per-test TRUNCATE and for tests/e2e/fixtures_test.go,
// which stores the one expired link the API cannot create.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The two variables this pillar reads. TYNLO_TEST_DATABASE_URL carries the owner
// role: it is the connection the harness truncates links with and the one the
// expired-link fixture writes through. TYNLO_DATABASE_URL carries the serving
// role, tynlo_app, and only its credential is taken from it: the spawned process
// is pointed at the *test* database, so a run never touches the development one
// and never needs the owner's rights to serve (docs/design.md §6).
const (
	envTestDatabaseURL = "TYNLO_TEST_DATABASE_URL"
	envAppDatabaseURL  = "TYNLO_DATABASE_URL"
)

// The optional variables the harness fixes for the spawned process.
const (
	// envBaseURL, envHTTPAddr and envDrainPeriod are the rest of the
	// configuration: the base the short links are composed from is the address
	// this run reserved, so a Location a test follows lands back on the process
	// under test, and the drain period is nothing because a test run has no load
	// balancer to wait for. The owner credential is not here at all: the serving
	// process never receives it (docs/design.md §6, ADR-20).
	envBaseURL     = "TYNLO_BASE_URL"
	envHTTPAddr    = "TYNLO_HTTP_ADDR"
	envDrainPeriod = "TYNLO_DRAIN_PERIOD"
	drainPeriod    = "0s"
)

// The deadlines of the harness. A boot that never answers fails the run with the
// server's own log instead of hanging it.
const (
	bootTimeout     = 30 * time.Second
	bootPollPeriod  = 50 * time.Millisecond
	shutdownTimeout = 20 * time.Second
	requestTimeout  = 10 * time.Second
)

// The two media types of docs/design.md §4.
const (
	jsonContentType    = "application/json"
	problemContentType = "application/problem+json"
)

// The package state TestMain fills in for the tests.
var (
	// serviceBaseURL is the absolute base of the started process, the same value
	// it was configured with as TYNLO_BASE_URL.
	serviceBaseURL string

	// ownerPool is the owner connection of TYNLO_TEST_DATABASE_URL. It is the
	// only writer of the pillar besides the API under test: the per-test
	// truncate and the expired-link fixture go through it.
	ownerPool *pgxpool.Pool

	// httpClient sends every test request. It never follows a redirect, because
	// the 302 itself is what the pillar asserts, and it is bounded by a timeout
	// so a wedged server fails a test instead of hanging the run.
	httpClient = &http.Client{
		Timeout: requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

// TestMain builds the binary once, starts it against the test database and ends
// it after the run.
//
// It registers no cleanup of its own on a *testing.T: a boot failure is reported
// with the server's log and a non-zero exit code, because a pillar that cannot
// reach the database has proven nothing.
func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

// runMain is TestMain with its exit code as a value, so every branch that ends
// the run says why.
func runMain(m *testing.M) int {
	testURL := strings.TrimSpace(os.Getenv(envTestDatabaseURL))
	if testURL == "" {
		// No database: nothing is built and nothing is started. Every test skips
		// through requireDatabase, naming the variable, so this branch proves
		// nothing on its own and reports nothing to hide.
		return m.Run()
	}

	appURL := strings.TrimSpace(os.Getenv(envAppDatabaseURL))
	if appURL == "" {
		fmt.Fprintf(os.Stderr, "tests/e2e: %s is set but %s is not: the serving role's connection string is what the spawned process is given, with the database of %s\n",
			envTestDatabaseURL, envAppDatabaseURL, envTestDatabaseURL)

		return 1
	}

	applicationURL, err := databaseURLOf(appURL, testURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tests/e2e: %v\n", err)

		return 1
	}

	dir, err := os.MkdirTemp("", "tynlo-e2e-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "tests/e2e: create the temporary directory: %v\n", err)

		return 1
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			fmt.Fprintf(os.Stderr, "tests/e2e: remove %s: %v\n", dir, removeErr)
		}
	}()

	svc, err := startService(dir, applicationURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tests/e2e: %v\n", err)

		return 1
	}

	serviceBaseURL = svc.baseURL

	owner, err := pgxpool.New(context.Background(), testURL)
	if err != nil {
		if stopErr := stopServer(svc); stopErr != nil {
			fmt.Fprintf(os.Stderr, "tests/e2e: %v\n", stopErr)
		}

		fmt.Fprintf(os.Stderr, "tests/e2e: open the owner connection: %v\n", err)

		return 1
	}
	ownerPool = owner

	code := m.Run()

	owner.Close()

	if stopErr := stopServer(svc); stopErr != nil {
		fmt.Fprintf(os.Stderr, "tests/e2e: %v\n", stopErr)

		if code == 0 {
			code = 1
		}
	}

	return code
}

// databaseURLOf returns the serving role's connection string with the database
// of testURL: the app credential from appURL, the test database from testURL.
//
// It is what keeps a run from serving the development database: the process
// under test is given the same database the harness truncates and the fixture
// writes to, and the app role is the one the service runs as in production.
func databaseURLOf(appURL, testURL string) (string, error) {
	app, err := url.Parse(appURL)
	if err != nil {
		return "", fmt.Errorf("%s is not a parsable URL", envAppDatabaseURL)
	}

	test, err := url.Parse(testURL)
	if err != nil {
		return "", fmt.Errorf("%s is not a parsable URL", envTestDatabaseURL)
	}

	if test.Path == "" || test.Path == "/" {
		return "", fmt.Errorf("%s does not name a database", envTestDatabaseURL)
	}

	app.Path = test.Path
	app.RawPath = ""

	return app.String(), nil
}

// service is the process under test: where it listens, the file its records go
// to, and the channel its exit arrives on.
type service struct {
	baseURL string
	cmd     *exec.Cmd
	logPath string
	exited  chan error
}

// startService builds cmd/api into dir, reserves a free port, starts the process
// with the application URL and waits until GET /livez answers 200.
//
// The port is reserved by listening on 127.0.0.1:0 and closing the listener, so
// two runs never collide and no test carries a fixed port (docs/design.md §6).
func startService(dir, applicationURL string) (*service, error) {
	binary, err := buildAPI(dir)
	if err != nil {
		return nil, err
	}

	addr, err := reserveAddr()
	if err != nil {
		return nil, err
	}

	logPath := filepath.Join(dir, "server.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, fmt.Errorf("create the server log: %w", err)
	}

	svc := &service{
		baseURL: "http://" + addr,
		cmd:     exec.Command(binary),
		logPath: logPath,
		exited:  make(chan error, 1),
	}
	svc.cmd.Stdout = logFile
	svc.cmd.Stderr = logFile
	svc.cmd.Env = []string{
		envAppDatabaseURL + "=" + applicationURL,
		envBaseURL + "=" + svc.baseURL,
		envHTTPAddr + "=" + addr,
		envDrainPeriod + "=" + drainPeriod,
	}

	startErr := svc.cmd.Start()

	// The child holds its own descriptor, so this copy is closed either way.
	if closeErr := logFile.Close(); closeErr != nil && startErr == nil {
		startErr = fmt.Errorf("close the server log: %w", closeErr)
	}
	if startErr != nil {
		return nil, fmt.Errorf("start the server process: %w", startErr)
	}

	go func() { svc.exited <- svc.cmd.Wait() }()

	if err := svc.waitLivez(); err != nil {
		stopErr := stopServer(svc)
		if stopErr != nil {
			return nil, fmt.Errorf("%w; %v", err, stopErr)
		}

		return nil, err
	}

	return svc, nil
}

// buildAPI builds cmd/api once into dir, which is outside the repository, so a
// run leaves no artifact behind.
func buildAPI(dir string) (string, error) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		return "", fmt.Errorf("resolve the repository root: %w", err)
	}

	binary := filepath.Join(dir, "tynlo-e2e")
	build := exec.Command("go", "build", "-o", binary, "./cmd/api")
	build.Dir = root
	build.Stderr = os.Stderr

	if err := build.Run(); err != nil {
		return "", fmt.Errorf("build ./cmd/api: %w", err)
	}

	return binary, nil
}

// reserveAddr returns a free 127.0.0.1 address as host:port.
func reserveAddr() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("reserve a port: %w", err)
	}

	addr := listener.Addr().String()

	if err := listener.Close(); err != nil {
		return "", fmt.Errorf("release the reserved port: %w", err)
	}

	return addr, nil
}

// waitLivez waits for the process to answer GET /livez with 200, which is the
// one route that answers without touching the database: it proves the listener
// is up, not that storage is.
func (s *service) waitLivez() error {
	deadline := time.Now().Add(bootTimeout)
	client := &http.Client{Timeout: requestTimeout}

	for {
		select {
		case exitErr := <-s.exited:
			return fmt.Errorf("the server process exited before answering GET /livez (%v):\n%s",
				exitErr, s.tail())
		default:
		}

		ready, err := pingLivez(client, s.baseURL+"/livez")
		if err != nil {
			return err
		}
		if ready {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("the server did not answer GET /livez with 200 within %s:\n%s",
				bootTimeout, s.tail())
		}

		time.Sleep(bootPollPeriod)
	}
}

// pingLivez sends one liveness request and reports whether it was answered with
// the 200 of a listening process.
func pingLivez(client *http.Client, url string) (bool, error) {
	resp, err := client.Get(url)
	if err != nil {
		// A refused connection is the process still binding its port, which is
		// what the caller's deadline is for.
		return false, nil
	}

	body, readErr := readAndClose(resp.Body)
	if readErr != nil {
		return false, fmt.Errorf("read GET /livez: %w", readErr)
	}

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("GET /livez answered %d: %s", resp.StatusCode, body)
	}

	return true, nil
}

// stopServer terminates the process: SIGTERM starts the drain of §6, and a
// process still running after the grace period is killed, so a wedged server
// never hangs the run.
func stopServer(s *service) error {
	if s == nil || s.cmd.Process == nil {
		return nil
	}

	if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("signal the server process: %w", err)
	}

	select {
	case exitErr := <-s.exited:
		if exitErr != nil {
			return fmt.Errorf("the server process exited with a failure: %w\n%s", exitErr, s.tail())
		}

		return nil
	case <-time.After(shutdownTimeout):
		if killErr := s.cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			return fmt.Errorf("kill the server process: %w", killErr)
		}

		// The killed process is reaped before the run ends, so no child outlives
		// it; its exit is a failure by construction and only reports what the
		// timeout already said.
		exitErr := <-s.exited

		return fmt.Errorf("the server process did not exit within %s of SIGTERM and was killed (%v):\n%s",
			shutdownTimeout, exitErr, s.tail())
	}
}

// tail returns the last lines the process wrote, which is what a boot or a
// shutdown failure is read from.
func (s *service) tail() string {
	content, err := os.ReadFile(s.logPath)
	if err != nil {
		return fmt.Sprintf("(the server log %s could not be read: %v)", s.logPath, err)
	}

	const maxTail = 8192
	if len(content) > maxTail {
		content = content[len(content)-maxTail:]
	}

	return string(content)
}

// requireDatabase skips the calling test when the pillar has no database,
// naming the variable it is missing. The skip lives here and nowhere else, so no
// test fails for an absent external service and none passes without one.
//
// The variable is read here and not only in TestMain on purpose: Go's test cache
// records an environment lookup made inside a test and does not record one made
// by TestMain before the run, so a skipped run would otherwise be replayed as a
// pass once the database was configured. Reading it in the test makes the two
// situations two cache entries.
func requireDatabase(t *testing.T) {
	t.Helper()

	if strings.TrimSpace(os.Getenv(envTestDatabaseURL)) == "" {
		t.Skipf("%s is not set: the e2e pillar needs the real database of Docker Compose", envTestDatabaseURL)
	}

	if ownerPool == nil || serviceBaseURL == "" {
		t.Fatalf("the harness composed nothing although %s is set: TestMain failed before the run", envTestDatabaseURL)
	}
}

// truncate empties links before the test reads anything and again when it ends.
//
// The cleanup is registered per test, not once for the run, so a failing test
// leaves nothing behind and no test depends on another or on state a previous
// one left (docs/design.md §7). It is a TRUNCATE and not a DELETE, because the
// owner role owns the table while the serving role may not delete a row.
func truncate(t *testing.T) {
	t.Helper()

	truncateNow(t)
	t.Cleanup(func() { truncateNow(t) })
}

// truncateNow runs the TRUNCATE the test and its cleanup share.
func truncateNow(t *testing.T) {
	t.Helper()

	if _, err := ownerPool.Exec(context.Background(), "TRUNCATE links"); err != nil {
		t.Fatalf("truncate links: %v (does %s hold the 0001_create_links schema?)", err, envTestDatabaseURL)
	}
}

// storedLink is one links row as the store holds it, read with the owner
// connection so a test sees what was really written, never what the response
// claimed.
type storedLink struct {
	destination string
	expiresAt   *time.Time
}

// readLink returns the row stored under code.
func readLink(t *testing.T, code string) storedLink {
	t.Helper()

	var row storedLink
	err := ownerPool.
		QueryRow(context.Background(), "SELECT destination_url, expires_at FROM links WHERE code = $1", code).
		Scan(&row.destination, &row.expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("no row is stored under code %q", code)
	}
	if err != nil {
		t.Fatalf("read the row stored under %q: %v", code, err)
	}

	return row
}

// countLinks returns how many rows links holds, which is how a negative case
// proves it wrote nothing.
func countLinks(t *testing.T) int {
	t.Helper()

	var count int
	if err := ownerPool.QueryRow(context.Background(), "SELECT count(*) FROM links").Scan(&count); err != nil {
		t.Fatalf("count the rows of links: %v", err)
	}

	return count
}

// response is one response of the service read whole, so a test asserts the
// status, the headers and the body without managing the stream.
type response struct {
	status int
	header http.Header
	body   []byte
}

// newRequest builds a request against the started process.
func newRequest(t *testing.T, method, path string) *http.Request {
	t.Helper()

	req, err := http.NewRequest(method, serviceBaseURL+path, nil)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}

	return req
}

// doRequest sends req and reads the response whole.
func doRequest(t *testing.T, req *http.Request) response {
	t.Helper()

	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}

	body, readErr := readAndClose(resp.Body)
	if readErr != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, readErr)
	}

	return response{status: resp.StatusCode, header: resp.Header, body: body}
}

// get sends one GET request.
func get(t *testing.T, path string) response {
	t.Helper()

	return doRequest(t, newRequest(t, http.MethodGet, path))
}

// post sends one POST request with the payload a test built.
func post(t *testing.T, path string, payload createPayload) response {
	t.Helper()

	req := newRequest(t, http.MethodPost, path)
	req.Header.Set("Content-Type", payload.contentType)
	req.Body = io.NopCloser(bytes.NewReader(payload.body))
	req.ContentLength = int64(len(payload.body))

	return doRequest(t, req)
}

// readAndClose reads a body and closes it, so neither the tests nor the boot
// poll can forget the close or leave the error unchecked.
func readAndClose(body io.ReadCloser) ([]byte, error) {
	content, readErr := io.ReadAll(body)

	closeErr := body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read the body: %w", readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close the body: %w", closeErr)
	}

	return content, nil
}

// requireContentType fails unless the response carries a Content-Type starting
// with want: gin appends its charset to the JSON media type, and the media type
// is the part of it §4 pins.
func (r response) requireContentType(t *testing.T, want string) {
	t.Helper()

	if got := r.header.Get("Content-Type"); !strings.HasPrefix(got, want) {
		t.Fatalf("Content-Type = %q, want %q", got, want)
	}
}

// json decodes the body into into, failing with the body when it does not parse.
func (r response) json(t *testing.T, into any) {
	t.Helper()

	if err := json.Unmarshal(r.body, into); err != nil {
		t.Fatalf("decode the body %s: %v", r.body, err)
	}
}

// problemDocument is the RFC 9457 shape of docs/design.md §4 as a client reads
// it.
//
// It is declared here and not decoded through internal/shared/problem: an
// assertion that shares the encoder's type agrees with the encoder even when
// both are wrong about the wire contract, and this pillar exists to read the
// wire.
type problemDocument struct {
	Type     string         `json:"type"`
	Title    string         `json:"title"`
	Status   int            `json:"status"`
	Detail   string         `json:"detail"`
	Instance string         `json:"instance"`
	Code     string         `json:"code"`
	Reason   string         `json:"reason"`
	Errors   []problemField `json:"errors"`
}

// problemField is one element of the errors[] extension.
type problemField struct {
	Pointer string `json:"pointer"`
	Code    string `json:"code"`
	Detail  string `json:"detail"`
}

// problem asserts the problem media type and the status, and returns the
// document decoded, so a test reads the members it is about.
func (r response) problem(t *testing.T, status int) problemDocument {
	t.Helper()

	r.requireContentType(t, problemContentType)

	if r.status != status {
		t.Fatalf("status = %d, want %d (body: %s)", r.status, status, r.body)
	}

	var doc problemDocument
	r.json(t, &doc)

	if doc.Status != status {
		t.Errorf("the document's status = %d, want the %d the response carried", doc.Status, status)
	}

	return doc
}
