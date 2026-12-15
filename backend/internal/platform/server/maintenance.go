package server

import (
	"context"
	"time"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/aca/dutyrosters"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/trn/transportvehicles"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/files"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/importer"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/jobs"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/notify"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/storage"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/tenancy"
)

// RunMaintenance removes data that has outlived its retention: import batches (and their staged rows) past their
// expiry, finished jobs, notifications read more than 90 days ago and (when store is not nil) uploads that were never
// confirmed, and it tops up the duty assignments of every active duty roster (ACA-09) for the next 30 days. It also sends the day's vehicle document expiry reminders to the Transport managers, or the Principals when there is none (each once). It runs once straight away and then every `every` until ctx ends. now is the clock
// (time.Now in production). A failed pass is reported to onError and tried again on the next tick. Several instances
// may run it at once: the deletes are idempotent and a reminder is recorded once.
func RunMaintenance(ctx context.Context, db tenancy.Beginner, store storage.Store, every time.Duration, now func() time.Time, onError func(error)) {
	pass := func() {
		if _, err := importer.PurgeExpired(ctx, db, now()); err != nil && ctx.Err() == nil && onError != nil {
			onError(err)
		}
		if _, err := jobs.PurgeFinished(ctx, db, now()); err != nil && ctx.Err() == nil && onError != nil {
			onError(err)
		}
		if _, err := notify.PurgeRead(ctx, db, now()); err != nil && ctx.Err() == nil && onError != nil {
			onError(err)
		}
		if _, err := dutyrosters.TopUpAll(ctx, db, now()); err != nil && ctx.Err() == nil && onError != nil {
			onError(err)
		}
		if _, err := transportvehicles.SendExpiryReminders(ctx, db, now()); err != nil && ctx.Err() == nil && onError != nil {
			onError(err)
		}
		if store != nil {
			if _, err := files.CleanupPending(ctx, db, store, now(), files.PendingMaxAge, files.CleanupBatch, files.CleanupMaxPerRun); err != nil && ctx.Err() == nil && onError != nil {
				onError(err)
			}
		}
	}
	pass()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pass()
		}
	}
}
