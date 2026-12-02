package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"splitpay/backend/internal/store/postgres"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "usage: migrate <up|down|status>\n")
		os.Exit(1)
	}

	cmd := strings.ToLower(strings.TrimSpace(os.Args[1]))
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		fmt.Fprintln(os.Stderr, "error: DATABASE_URL is required")
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = db.Close() }()

	switch cmd {
	case "up":
		results, err := postgres.MigrateUp(ctx, db)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		if len(results) == 0 {
			fmt.Println("migrations: already up to date")
			return
		}
		for _, r := range results {
			fmt.Printf("applied %s (%s)\n", r.Source.Path, r.Duration.Round(time.Millisecond))
		}
	case "down":
		res, err := postgres.MigrateDown(ctx, db)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		if res == nil {
			fmt.Println("migrations: nothing to roll back")
			return
		}
		fmt.Printf("rolled back %s (%s)\n", res.Source.Path, res.Duration.Round(time.Millisecond))
	case "status":
		statuses, err := postgres.MigrateStatus(ctx, db)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		for _, st := range statuses {
			fmt.Printf("%-8s %s\n", st.State, st.Source.Path)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q (expected up, down, or status)\n", cmd)
		os.Exit(1)
	}
}
