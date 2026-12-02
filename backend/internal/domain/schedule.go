package domain

import (
	"fmt"
	"time"
)

// BuildInstallmentSchedule computes four installment amounts and America/Chicago
// calendar due dates for amountCents relative to now.
func BuildInstallmentSchedule(now time.Time, loc *time.Location, amountCents int64) ([]InstallmentPlan, error) {
	if loc == nil {
		return nil, fmt.Errorf("%w: timezone location is required", ErrInvalidInput)
	}
	if err := ValidateAmountCents(amountCents); err != nil {
		return nil, err
	}

	localNow := now.In(loc)
	baseDate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)

	base := amountCents / int64(InstallmentCount)
	rem := amountCents % int64(InstallmentCount)

	plans := make([]InstallmentPlan, 0, InstallmentCount)
	var sum int64
	for i := 0; i < InstallmentCount; i++ {
		amount := base
		if int64(i) < rem {
			amount = base + 1
		}
		due := baseDate.AddDate(0, 0, InstallmentDueDayOffsets[i])
		plans = append(plans, InstallmentPlan{
			Sequence:    i + 1,
			AmountCents: amount,
			DueDate:     due,
		})
		sum += amount
	}
	if sum != amountCents {
		return nil, fmt.Errorf("installment schedule sum %d != amount %d", sum, amountCents)
	}
	return plans, nil
}
