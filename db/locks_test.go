package db

import "testing"

func TestAdvisoryLockRegistryUnique(t *testing.T) {
	t.Parallel()
	locks := map[string]int64{
		"schemaMigrationLockKey":     schemaMigrationLockKey,
		"TestSuiteAdvisoryLockKey":   TestSuiteAdvisoryLockKey,
		"companyScopeMutationLock":   companyScopeMutationLock,
		"findingEvidenceLockKey":     findingEvidenceLockKey,
		"findingRetesterSeedLockKey": findingRetesterSeedLockKey,
		"findingCaseTaskLockBase":    findingCaseTaskLockBase,
	}
	seen := make(map[int64]string, len(locks))
	for name, key := range locks {
		if prev, dup := seen[key]; dup {
			t.Fatalf("advisory lock key collision: %s and %s share %d", prev, name, key)
		}
		seen[key] = name
	}
	if findingCaseTaskLockKey(1) <= findingCaseTaskLockBase {
		t.Fatalf("findingCaseTaskLockKey(1) = %d, want > %d", findingCaseTaskLockKey(1), findingCaseTaskLockBase)
	}
}
