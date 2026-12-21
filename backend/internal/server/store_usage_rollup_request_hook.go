package server

import "time"

const usageRollupLockNamespace = 0x54555231

// rollupLockHour matches the UTC-hour advisory key of database mutation triggers.
func rollupLockHour(at time.Time) int64 { return at.UTC().Truncate(time.Hour).Unix() / 3600 }
