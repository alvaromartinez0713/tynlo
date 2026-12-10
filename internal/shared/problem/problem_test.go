// Colocated with the package on purpose, which docs/design.md §7 otherwise
// forbids. The encoder is a pure rule: the RFC 9457 member set, the omitempty
// behaviour of reason and errors[], and the code → type URI mapping are facts
// about the struct tags and TypeURI itself. The pillars assert documents that
// handlers built, so a regression here would surface there only as a distant
// failure that names no encoder. T5 authorizes this exception.
package problem

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTypeURI(t *testing.T) {
	tests := []struct {
		name string
		code string
		want string
	}{
		{name: "one word", code: "not_found", want: "https://tynlo.link/problems/not-found"},
		{name: "two words", code: "invalid_url", want: "https://tynlo.link/problems/invalid-url"},
		{name: "three words", code: "code_generation_exhausted", want: "https://tynlo.link/problems/code-generation-exhausted"},
		{name: "validation reason", code: "ttl_too_short", want: "https://tynlo.link/problems/ttl-too-short"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TypeURI(tt.code); got != tt.want {
				t.Fatalf("TypeURI(%q) = %q, want %q", tt.code, got, tt.want)
			}
		})
	}
}

func TestWrite(t *testing.T) {
	tests := []struct {
		name       string
		doc        Document
		wantStatus int
		wantBody   string
		wantAbsent []string
	}{
		{
			name: "reason and errors present",
			doc: Document{
				Type:     TypeURI("invalid_url"),
				Title:    "Invalid destination URL",
				Status:   422,
				Detail:   "destination must be an absolute http or https URL",
				Instance: "/api/v1/links",
				Code:     "invalid_url",
				Reason:   "missing_scheme",
				Errors: []FieldError{
					{
						Pointer: "/url",
						Code:    "missing_scheme",
						Detail:  "destination must start with http:// or https://",
					},
				},
			},
			wantStatus: 422,
			wantBody:   `{"type":"https://tynlo.link/problems/invalid-url","title":"Invalid destination URL","status":422,"detail":"destination must be an absolute http or https URL","instance":"/api/v1/links","code":"invalid_url","reason":"missing_scheme","errors":[{"pointer":"/url","code":"missing_scheme","detail":"destination must start with http:// or https://"}]}`,
		},
		{
			name: "reason and errors absent are omitted, not null",
			doc: Document{
				Type:     TypeURI("not_found"),
				Title:    "Not found",
				Status:   404,
				Detail:   "no link with that code",
				Instance: "/aB3xK9z",
				Code:     "not_found",
			},
			wantStatus: 404,
			wantBody:   `{"type":"https://tynlo.link/problems/not-found","title":"Not found","status":404,"detail":"no link with that code","instance":"/aB3xK9z","code":"not_found"}`,
			wantAbsent: []string{"reason", "errors"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()

			if err := Write(rec, tt.doc); err != nil {
				t.Fatalf("Write() error = %v", err)
			}

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}

			if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
				t.Errorf("Content-Type = %q, want %q", got, "application/problem+json")
			}

			if got := rec.Body.String(); got != tt.wantBody {
				t.Errorf("body = %s, want %s", got, tt.wantBody)
			}

			var decoded map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("body is not JSON: %v", err)
			}

			if got, want := decoded["type"], tt.doc.Type; got != want {
				t.Errorf("decoded type = %v, want %q", got, want)
			}
			if got, want := decoded["title"], tt.doc.Title; got != want {
				t.Errorf("decoded title = %v, want %q", got, want)
			}
			if got, want := decoded["status"], float64(tt.wantStatus); got != want {
				t.Errorf("decoded status = %v, want %v", got, want)
			}
			if got, want := decoded["detail"], tt.doc.Detail; got != want {
				t.Errorf("decoded detail = %v, want %q", got, want)
			}
			if got, want := decoded["instance"], tt.doc.Instance; got != want {
				t.Errorf("decoded instance = %v, want %q", got, want)
			}
			if got, want := decoded["code"], tt.doc.Code; got != want {
				t.Errorf("decoded code = %v, want %q", got, want)
			}

			for _, key := range tt.wantAbsent {
				if _, ok := decoded[key]; ok {
					t.Errorf("decoded %q = %v, want the member omitted", key, decoded[key])
				}
			}
		})
	}
}

func TestWriteReturnsTheWriteError(t *testing.T) {
	want := errors.New("write failed")

	err := Write(failingWriter{err: want}, Document{Type: TypeURI("internal_error"), Status: 500})
	if !errors.Is(err, want) {
		t.Fatalf("Write() error = %v, want %v", err, want)
	}
}

type failingWriter struct {
	err error
}

func (w failingWriter) Header() http.Header { return http.Header{} }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func (w failingWriter) WriteHeader(int) {}
