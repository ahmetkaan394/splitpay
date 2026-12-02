package postgres

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

func TestValidateTestDatabaseURL(t *testing.T) {
	tests := []struct {
		name    string
		testURL string
		devURL  string
		wantErr bool
	}{
		{
			name:    "valid distinct test db",
			testURL: "postgres://localhost:5432/splitpay_test?sslmode=disable",
			devURL:  "postgres://localhost:5432/splitpay_dev?sslmode=disable",
			wantErr: false,
		},
		{
			name:    "empty test url rejected",
			testURL: "",
			devURL:  "postgres://localhost:5432/splitpay_dev?sslmode=disable",
			wantErr: true,
		},
		{
			name:    "same url as dev rejected",
			testURL: "postgres://localhost:5432/splitpay_test?sslmode=disable",
			devURL:  "postgres://localhost:5432/splitpay_test?sslmode=disable",
			wantErr: true,
		},
		{
			name:    "dev db name without _test suffix rejected",
			testURL: "postgres://localhost:5432/splitpay_dev?sslmode=disable",
			devURL:  "",
			wantErr: true,
		},
		{
			name:    "default postgres db rejected",
			testURL: "postgres://localhost:5432/postgres?sslmode=disable",
			devURL:  "",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTestDatabaseURL(tc.testURL, tc.devURL)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

// integrationTestLockKey serializes migrate/truncate across packages that share TEST_DATABASE_URL.
const integrationTestLockKey int64 = 0x53504C54 // 'SPLT'

func acquireIntegrationTestLock(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Hold lock on a dedicated connection so pool reuse cannot unlock/steal it.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open lock connection: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, integrationTestLockKey); err != nil {
		_ = conn.Close()
		t.Fatalf("acquire integration test advisory lock: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, integrationTestLockKey)
		_ = conn.Close()
	})
}

func openIntegrationTestDB(t *testing.T) *sql.DB {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping PostgreSQL integration test in -short mode")
	}

	testURL := os.Getenv("TEST_DATABASE_URL")
	devURL := os.Getenv("DATABASE_URL")
	if err := ValidateTestDatabaseURL(testURL, devURL); err != nil {
		t.Fatalf("unsafe integration test database configuration: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	db, err := Open(ctx, testURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	acquireIntegrationTestLock(t, db)

	if _, err := MigrateUp(ctx, db); err != nil {
		t.Fatalf("apply migrations on test database: %v", err)
	}

	resetTestTables(t, db)
	return db
}

func resetTestTables(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `TRUNCATE TABLE installments, purchases, refresh_tokens, auth_sessions, users CASCADE`); err != nil {
		t.Fatalf("truncate test tables: %v", err)
	}
}

// resetAuthTables is retained for older call sites; it resets all Phase 1+2 tables.
func resetAuthTables(t *testing.T, db *sql.DB) {
	resetTestTables(t, db)
}
