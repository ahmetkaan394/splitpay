package domain_test

import (
	"errors"
	"testing"
	"time"

	"splitpay/backend/internal/domain"
)

func mustChicago(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatalf("load America/Chicago: %v", err)
	}
	return loc
}

func TestBuildInstallmentScheduleExactDivision(t *testing.T) {
	loc := mustChicago(t)
	now := time.Date(2026, 3, 10, 15, 30, 0, 0, loc)

	plans, err := domain.BuildInstallmentSchedule(now, loc, 10000)
	if err != nil {
		t.Fatalf("BuildInstallmentSchedule: %v", err)
	}
	if len(plans) != 4 {
		t.Fatalf("got %d installments, want 4", len(plans))
	}
	wantAmounts := []int64{2500, 2500, 2500, 2500}
	wantOffsets := []int{0, 14, 28, 42}
	var sum int64
	for i, p := range plans {
		if p.Sequence != i+1 {
			t.Fatalf("seq[%d]=%d", i, p.Sequence)
		}
		if p.AmountCents != wantAmounts[i] {
			t.Fatalf("amount[%d]=%d want %d", i, p.AmountCents, wantAmounts[i])
		}
		wantDate := time.Date(2026, 3, 10, 0, 0, 0, 0, loc).AddDate(0, 0, wantOffsets[i])
		if !p.DueDate.Equal(wantDate) {
			t.Fatalf("due[%d]=%s want %s", i, p.DueDate, wantDate)
		}
		sum += p.AmountCents
	}
	if sum != 10000 {
		t.Fatalf("sum=%d", sum)
	}
}

func TestBuildInstallmentScheduleRemainders(t *testing.T) {
	loc := mustChicago(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, loc)

	cases := []struct {
		amount int64
		want   []int64
	}{
		{10001, []int64{2501, 2500, 2500, 2500}},
		{10002, []int64{2501, 2501, 2500, 2500}},
		{10003, []int64{2501, 2501, 2501, 2500}},
	}
	for _, tc := range cases {
		plans, err := domain.BuildInstallmentSchedule(now, loc, tc.amount)
		if err != nil {
			t.Fatalf("amount %d: %v", tc.amount, err)
		}
		var sum int64
		for i, p := range plans {
			if p.AmountCents != tc.want[i] {
				t.Fatalf("amount %d seq %d: got %d want %d", tc.amount, i+1, p.AmountCents, tc.want[i])
			}
			sum += p.AmountCents
		}
		if sum != tc.amount {
			t.Fatalf("amount %d sum=%d", tc.amount, sum)
		}
	}
}

func TestBuildInstallmentScheduleBounds(t *testing.T) {
	loc := mustChicago(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)

	if _, err := domain.BuildInstallmentSchedule(now, loc, 99); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("99: want ErrInvalidInput, got %v", err)
	}
	if _, err := domain.BuildInstallmentSchedule(now, loc, 100); err != nil {
		t.Fatalf("100: %v", err)
	}
	if _, err := domain.BuildInstallmentSchedule(now, loc, 10_000_000); err != nil {
		t.Fatalf("max: %v", err)
	}
	if _, err := domain.BuildInstallmentSchedule(now, loc, 10_000_001); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("over max: want ErrInvalidInput, got %v", err)
	}
	if _, err := domain.BuildInstallmentSchedule(now, nil, 1000); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("nil loc: want ErrInvalidInput, got %v", err)
	}
}

func TestBuildInstallmentScheduleUTCToChicagoMidnightBoundary(t *testing.T) {
	loc := mustChicago(t)
	// 2026-03-11 04:30 UTC == 2026-03-10 23:30 America/Chicago (CST, UTC-5)
	now := time.Date(2026, 3, 11, 4, 30, 0, 0, time.UTC)
	plans, err := domain.BuildInstallmentSchedule(now, loc, 4000)
	if err != nil {
		t.Fatalf("BuildInstallmentSchedule: %v", err)
	}
	want := time.Date(2026, 3, 10, 0, 0, 0, 0, loc)
	if !plans[0].DueDate.Equal(want) {
		t.Fatalf("due0=%s want %s", plans[0].DueDate, want)
	}
}

func TestBuildInstallmentScheduleDSTSpringForward(t *testing.T) {
	loc := mustChicago(t)
	// US spring forward 2026-03-08 02:00 -> 03:00. Start on March 1 so offsets cross DST.
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, loc)
	plans, err := domain.BuildInstallmentSchedule(now, loc, 4000)
	if err != nil {
		t.Fatalf("BuildInstallmentSchedule: %v", err)
	}
	wantDates := []time.Time{
		time.Date(2026, 3, 1, 0, 0, 0, 0, loc),
		time.Date(2026, 3, 15, 0, 0, 0, 0, loc),
		time.Date(2026, 3, 29, 0, 0, 0, 0, loc),
		time.Date(2026, 4, 12, 0, 0, 0, 0, loc),
	}
	for i, p := range plans {
		if !p.DueDate.Equal(wantDates[i]) {
			t.Fatalf("spring due[%d]=%s want %s", i, p.DueDate.Format("2006-01-02"), wantDates[i].Format("2006-01-02"))
		}
	}
}

func TestBuildInstallmentScheduleDSTFallBack(t *testing.T) {
	loc := mustChicago(t)
	// US fall back 2026-11-01 02:00 -> 01:00. Start Oct 25 so offsets cross DST.
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, loc)
	plans, err := domain.BuildInstallmentSchedule(now, loc, 4000)
	if err != nil {
		t.Fatalf("BuildInstallmentSchedule: %v", err)
	}
	wantDates := []time.Time{
		time.Date(2026, 10, 25, 0, 0, 0, 0, loc),
		time.Date(2026, 11, 8, 0, 0, 0, 0, loc),
		time.Date(2026, 11, 22, 0, 0, 0, 0, loc),
		time.Date(2026, 12, 6, 0, 0, 0, 0, loc),
	}
	for i, p := range plans {
		if !p.DueDate.Equal(wantDates[i]) {
			t.Fatalf("fall due[%d]=%s want %s", i, p.DueDate.Format("2006-01-02"), wantDates[i].Format("2006-01-02"))
		}
	}
}

func TestCanonicalPurchaseRequestHashStable(t *testing.T) {
	a := domain.CanonicalPurchaseRequestHash("  Acme Store  ", 10001)
	b := domain.CanonicalPurchaseRequestHash("Acme Store", 10001)
	if a != b {
		t.Fatalf("hash not stable after trim: %s vs %s", a, b)
	}
	if len(a) != 64 {
		t.Fatalf("hash len=%d", len(a))
	}
	c := domain.CanonicalPurchaseRequestHash("Acme Store", 10002)
	if a == c {
		t.Fatal("different amounts must hash differently")
	}
}
