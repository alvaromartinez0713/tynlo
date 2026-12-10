// Package problem owns the RFC 9457 problem document: its struct, the writer
// that sets Content-Type: application/problem+json, and the builder of the type
// URI https://tynlo.link/problems/<code>.
//
// It is standard-library only. It knows no domain type, no domain sentinel and
// no status decision: the layer that turns a failure into a response passes all
// three in. The one sentinel it owns is ErrInvalidJSON, the transport-level
// result of a binding failure.
package problem

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrInvalidJSON is the sentinel a binding failure returns: the request body
// was not the JSON object the contract describes.
var ErrInvalidJSON = errors.New("invalid json")

const typeURIBase = "https://tynlo.link/problems/"

// CodeKey is the gin context key a handler publishes the stable problem code of
// the response under. The access record of that request carries it, which is
// what lets healthy and failed traffic be counted by code from one field.
//
// It is a plain string key because the key is the contract, not the symbol.
const CodeKey = "problem_code"

// Document is the RFC 9457 problem document, plus the stable machine-readable
// code and the optional extensions reason and errors.
type Document struct {
	Type     string       `json:"type"`
	Title    string       `json:"title"`
	Status   int          `json:"status"`
	Detail   string       `json:"detail"`
	Instance string       `json:"instance"`
	Code     string       `json:"code"`
	Reason   string       `json:"reason,omitempty"`
	Errors   []FieldError `json:"errors,omitempty"`
}

// FieldError is one entry of the errors[] extension: the JSON pointer of the
// offending field, the reason code and the human sentence.
type FieldError struct {
	Pointer string `json:"pointer"`
	Code    string `json:"code"`
	Detail  string `json:"detail"`
}

// TypeURI builds the type member for a code: the code is the body's stable
// discriminator, while the URI segment spells it with dashes, so invalid_url
// becomes https://tynlo.link/problems/invalid-url.
func TypeURI(code string) string {
	return typeURIBase + strings.ReplaceAll(code, "_", "-")
}

// Write renders the document: the problem media type, the caller's status and
// the encoded body. A marshal or write failure is returned, never ignored.
func Write(w http.ResponseWriter, doc Document) error {
	body, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("marshal problem document: %w", err)
	}

	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(doc.Status)

	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("write problem document: %w", err)
	}

	return nil
}
