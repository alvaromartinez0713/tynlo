package postgres

import (
	"context"
	"testing"
)

func TestOpenRefusesWhatItCannotSize(t *testing.T) {
	tests := []struct {
		name      string
		connStr   string
		maxConns  int32
		wantError bool
	}{
		{
			name:      "a non-positive pool ceiling never reaches the network",
			connStr:   "postgres://tynlo_app@localhost:5432/tynlo?sslmode=disable",
			maxConns:  0,
			wantError: true,
		},
		{
			name:      "an unparsable connection string never reaches the network",
			connStr:   "://not a url",
			maxConns:  10,
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool, err := Open(context.Background(), tt.connStr, tt.maxConns)
			if tt.wantError {
				if err == nil {
					pool.Close()
					t.Fatal("Open returned a pool and no error, want a refusal")
				}

				return
			}
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			pool.Close()
		})
	}
}
