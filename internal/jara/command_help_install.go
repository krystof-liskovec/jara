package jara

// Help for direct installs: Jara on a machine without Docker.
func init() {
	setup := commandHelp["setup"]
	setup.summary = "Check the agent CLIs for local use, or connect to a Jara host, register Docker host management, deploy a new host in Docker, or install Jara directly on a machine."
	commandHelp["setup"] = setup

	remote := commandHelp["remote"]
	remote.usage = "jara remote add|install|list|use|order|standby|remove ..."
	remote.examples = append(remote.examples, "jara remote install lab --host lab.example")
	commandHelp["remote"] = remote

	add := commandHelp["remote add"]
	add.options = append(add.options, "--command PATH    Absolute path of Jara on the host, when a noninteractive SSH session does not find `jara`.")
	commandHelp["remote add"] = add

	commandHelp["remote install"] = helpEntry{
		usage: "jara remote install NAME [--host HOST] [--port PORT] [--user USER] [--identity FILE] [-y]",
		summary: "Install Jara directly on a Linux or macOS machine over SSH, without Docker, and add it as remote NAME; " +
			"run it again to update that host to this client's version. Agents run there as the SSH user.",
		options: []string{
			"--host HOST       SSH hostname or alias (required the first time).",
			"--port PORT       SSH port; defaults to OpenSSH configuration.",
			"--user USER       SSH username.",
			"--identity FILE   SSH private key path.",
			"-y                Install without asking.",
		},
		examples: []string{
			"jara remote install lab --host lab.example",
			"jara remote install lab -y   # update",
		},
	}
}
