package db

// PostgreSQL advisory lock ID registry.
//
// Every advisory lock key used across ARTEX MUST be registered in this file so
// lock IDs never collide and cross-transaction lock ordering stays auditable.
//
// Lock acquisition order (outer -> inner; never invert):
//  1. schemaMigrationLockKey      (DDL startup / archive coordination)
//  2. findingEvidenceLockKey      (evidence filesystem + SQL references)
//  3. findingCaseTaskLockKey(id)  (per-task finding case / review mutations)
//
// Independent domain locks (never nested with the hierarchy above):
//   - TestSuiteAdvisoryLockKey    (cross-package PG test suite serialization)
//   - companyScopeMutationLock    (company scope rule mutations)
//   - findingRetesterSeedLockKey  (one-time retester builtin agent seeding)
const (
	// schemaMigrationLockKey serializes startup DDL and multi-table archive jobs.
	schemaMigrationLockKey int64 = 7337741001

	// TestSuiteAdvisoryLockKey serializes cross-package PostgreSQL integration
	// tests (db, server, agent) against a shared database instance.
	TestSuiteAdvisoryLockKey int64 = 7337741002

	// companyScopeMutationLock serializes company scope rule mutations.
	companyScopeMutationLock int64 = 7337741003

	// findingEvidenceLockKey covers the evidence filesystem as well as its SQL
	// references across readers, exports, reviews, and garbage collection.
	findingEvidenceLockKey int64 = 7337741004

	// findingRetesterSeedLockKey serializes one-time seeding of the built-in
	// finding retester agent during concurrent server initialization.
	findingRetesterSeedLockKey int64 = 7337741010

	// findingCaseTaskLockBase is the non-overlapping namespace base for per-task
	// finding case / review advisory locks: key = findingCaseTaskLockBase + taskID.
	findingCaseTaskLockBase int64 = 5100000000000000
)

func findingCaseTaskLockKey(taskID int64) int64 {
	return findingCaseTaskLockBase + taskID
}
