package credentials

import "time"

// SetLockWait changes how long a store waits for another ur, so that a test
// doesn't have to.
func (store *Store) SetLockWait(wait time.Duration) { store.lockWait = wait }
