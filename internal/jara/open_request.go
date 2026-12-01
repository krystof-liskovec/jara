package jara

// maxBackgroundPrompt bounds a prompt queued, scheduled or sent to a
// conversation in one request.
const maxBackgroundPrompt = 64 * 1024

// openRequest is `jara _open REQUEST` on a host: a device's request to open
// the launcher or a workspace's conversation in Jara's interface.
func openRequest(encoded string) error {
	var q Request
	if err := decode(encoded, &q); err != nil {
		return err
	}
	return remoteOpen(q)
}
