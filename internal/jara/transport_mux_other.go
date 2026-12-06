//go:build !unix

package jara

// sshMuxArgs shares no connections where OpenSSH has no control sockets
// (Windows): every short call opens its own connection.
func sshMuxArgs(Remote) []string { return nil }
