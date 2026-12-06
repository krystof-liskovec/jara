//go:build !unix

package jara

// Devices run agents only on Unix; elsewhere nothing competes for the start.
func lockLocalRunnerStart(string) (func(), error) { return func() {}, nil }
