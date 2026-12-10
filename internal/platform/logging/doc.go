// Package logging builds the JSON slog logger from the validated log level and
// installs it as the process default, so the pool, the migration tool and
// cmd/api all log without a logger injected.
//
// It also owns the correlation vocabulary: the request id travels in the
// context, never as a parameter of a use case, and the handler wrapper attaches
// it to every record it passes on. Nothing in this package knows about HTTP.
package logging
