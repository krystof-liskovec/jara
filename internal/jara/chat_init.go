package jara

// /init asks the agent, as an ordinary turn, to write the project's
// AGENTS.md, or to improve the one there.

func init() {
	chatExtraCommands["/init"] = (*chatUI).runChatInitCommand
}

const chatInitPrompt = `Please study this repository and write an AGENTS.md file at its root: the guide that coding agents (Codex, Claude Code and others) read before working here. If AGENTS.md already exists, improve it instead of starting over: keep what is still right, correct what is out of date, and add what is missing.

Base it on what you find in the repository (the README, build files, CI configuration, scripts, existing agent instructions such as CLAUDE.md, .cursor/rules, .cursorrules or .github/copilot-instructions.md, and the code itself), not on assumptions. Include:

1. Build, lint and test commands, including how to run a single test, and anything needed first (tools, generated files, services).
2. The layout: the main parts of the project, where they live and how they fit together; the big picture that takes reading several files to see, not a list of every folder.
3. Conventions that are not obvious from one file: code style and naming, error handling, testing practices, commit and pull request style, and rules the project enforces.

Keep it concise, about one or two screens of Markdown with short sections and bullets. Leave out generic advice that applies to any project and anything you cannot verify. If CLAUDE.md exists, make sure the two do not contradict each other. When you are done, summarize what you wrote or changed.`

func (u *chatUI) runChatInitCommand(string) error {
	if u.busy {
		u.printRole("system", "A turn is running. Use /cancel or wait for it to finish.\n")
		return nil
	}
	return u.sendPrompt(chatInitPrompt)
}
