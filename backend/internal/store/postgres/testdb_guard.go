package postgres

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ValidateTestDatabaseURL enforces strict safety guardrails before integration
// tests run migrations or destructive table cleanup:
//   - testURL must be non-empty (never falls back to DATABASE_URL)
//   - testURL must differ from devURL
//   - testURL must target a PostgreSQL database whose name ends with "_test"
func ValidateTestDatabaseURL(testURL, devURL string) error {
	testURL = strings.TrimSpace(testURL)
	devURL = strings.TrimSpace(devURL)

	if testURL == "" {
		return errors.New("TEST_DATABASE_URL is required for PostgreSQL integration tests (never falls back to DATABASE_URL)")
	}
	if devURL != "" && testURL == devURL {
		return errors.New("TEST_DATABASE_URL must be distinct from DATABASE_URL")
	}

	u, err := url.Parse(testURL)
	if err != nil {
		return fmt.Errorf("TEST_DATABASE_URL is invalid: %w", err)
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return fmt.Errorf("TEST_DATABASE_URL must use postgres:// or postgresql:// scheme, got %q", u.Scheme)
	}

	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" || !strings.HasSuffix(dbName, "_test") {
		return fmt.Errorf("TEST_DATABASE_URL database name %q must end with \"_test\" to protect development databases", dbName)
	}

	if devURL != "" {
		if devParsed, err := url.Parse(devURL); err == nil {
			devDBName := strings.TrimPrefix(devParsed.Path, "/")
			if strings.EqualFold(u.Host, devParsed.Host) && dbName == devDBName {
				return errors.New("TEST_DATABASE_URL targets the same host and database as DATABASE_URL")
			}
		}
	}

	return nil
}
