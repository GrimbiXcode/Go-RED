package engine

// SetFailedLimits changes the limits of failed messages for a test.
func SetFailedLimits(entries, size int) (restore func()) {
	oldEntries, oldSize := maxFailed, maxFailedSize
	maxFailed, maxFailedSize = entries, size
	return func() { maxFailed, maxFailedSize = oldEntries, oldSize }
}
