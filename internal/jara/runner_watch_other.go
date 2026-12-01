//go:build !linux

package jara

import "errors"

// newCheckoutWatcher has no implementation here yet (macOS would need
// FSEvents), so idle syncs fall back to checking the checkout periodically.
func newCheckoutWatcher(string, gitWatchDirs, func(string) bool) (checkoutWatcher, error) {
	return nil, errors.New("file watching is only implemented on Linux")
}
