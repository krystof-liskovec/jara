package jara

import (
	"strconv"
	"strings"
	"time"
)

func worktreeName(workspace Workspace, id string) string {
	label := strings.ToLower(workspaceTerminalTitle(workspace))
	var slug strings.Builder
	separator := false
	for _, r := range label {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			slug.WriteRune(r)
			separator = false
		} else if slug.Len() > 0 && !separator {
			slug.WriteByte('-')
			separator = true
		}
	}
	project := strings.Trim(slug.String(), "-")
	if len(project) > 18 {
		project = project[:18]
	}
	if project == "" {
		project = "workspace"
	}
	shortID := strings.TrimPrefix(id, "w-")
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	return "jara-" + project + "-" + shortID + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}
