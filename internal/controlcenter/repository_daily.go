package controlcenter

import (
	"context"
	"time"
)

// DailyWindow reads the owner's calendar days without the extended window used for rolling averages.
func (r *PostgresRepository) DailyWindow(ctx context.Context, ownerID int64, days DateRange, loc *time.Location) ([]DailyPoint, error) {
	return r.loadDailyWindow(ctx, ownerID, days, loc)
}
