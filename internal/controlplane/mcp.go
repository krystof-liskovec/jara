package controlplane

import (
	"context"
	"fmt"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/termout"
	"krystof.liskovec/jara/internal/wire"
)

const mcpUsage = `jara-cp mcp: MCP servers every session gets (or one workspace's sessions)

  jara-cp mcp                                   the servers the control plane defines
  jara-cp mcp add NAME [--workspace W] [--env K=V]... -- COMMAND [ARG...]
  jara-cp mcp add NAME [--workspace W] --url URL [--header K=V]...
  jara-cp mcp remove NAME [--workspace W]

A workspace's server replaces a global one of the same name. Sessions get
the servers when they start; settings may hold secrets, which are stored
encrypted and sent only to the machine running the session.
`

// sessionConfig is what a workspace's session gets from the CP.
func (s *Server) sessionConfig(ctx context.Context, workspace string) (*wire.SessionConfig, error) {
	servers, err := s.store.SessionMCPServers(ctx, workspace)
	if err != nil {
		return nil, err
	}
	c := &wire.SessionConfig{MCPServers: servers}
	if c.GitName, err = s.store.Meta(ctx, "git-name"); err != nil {
		return nil, err
	}
	c.GitEmail, err = s.store.Meta(ctx, "git-email")
	return c, err
}

// mcpAdmin serves the MCP commands of AdminRequest: Name is the server,
// Target the workspace or "" for every session.
func (s *Server) mcpAdmin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	scope := ""
	if r.Target != "" {
		w, err := s.store.Workspace(ctx, r.Target)
		if err != nil {
			return notFound(err, "workspace", r.Target)
		}
		scope = w.ID
	}
	switch r.Command {
	case "mcp-set":
		if r.MCP == nil {
			return fmt.Errorf("no server given")
		}
		return s.store.SetMCPServer(ctx, scope, r.Name, *r.MCP, "owner")
	case "mcp-remove":
		return notFound(s.store.RemoveMCPServer(ctx, scope, r.Name, "owner"), "MCP server", r.Name)
	case "mcp-list":
		list, err := s.store.MCPServers(ctx)
		if err != nil {
			return err
		}
		for i, e := range list {
			if e.Scope != "" {
				if w, err := s.store.Workspace(ctx, e.Scope); err == nil {
					list[i].Scope = w.Name
				}
			}
		}
		a.MCP = list
		return nil
	}
	return fmt.Errorf("unknown command %q", r.Command)
}

func mcpCommand(home string, args []string) error {
	if len(args) == 0 {
		a, err := Admin(home, AdminRequest{Command: "mcp-list"})
		if err != nil {
			return err
		}
		out := termout.Stdout()
		if len(a.MCP) == 0 {
			out.Info("No MCP servers yet.")
			out.Hint("Add one with `jara-cp mcp add`; `jara-cp mcp help` says how")
			return nil
		}
		table := out.Table("NAME", "FOR", "KIND", "UPDATED")
		for _, e := range a.MCP {
			scope := e.Scope
			if scope == "" {
				scope = "every session"
			}
			table.Row(e.Name, scope, e.Kind, time.Unix(e.UpdatedAt, 0).Format("2006-01-02 15:04"))
		}
		table.Flush()
		return nil
	}
	if args[0] == "help" || args[0] == "--help" || len(args) < 2 || args[0] != "add" && args[0] != "remove" {
		termout.Stdout().Help(mcpUsage)
		return nil
	}
	r := AdminRequest{Command: "mcp-remove", Name: args[1]}
	var server wire.MCPServer
	rest := args[2:]
	for len(rest) > 0 {
		flag := rest[0]
		if flag == "--" && args[0] == "add" {
			if len(rest) < 2 {
				return termout.Fail("Give the server's command after `--`", "See `jara-cp mcp help`")
			}
			server.Command, server.Args = rest[1], rest[2:]
			break
		}
		if len(rest) < 2 {
			return termout.Fail(flag+" needs a value", "See `jara-cp mcp help`")
		}
		value := rest[1]
		rest = rest[2:]
		switch {
		case flag == "--workspace":
			r.Target = value
		case flag == "--url" && args[0] == "add":
			server.URL = value
		case (flag == "--env" || flag == "--header") && args[0] == "add":
			key, val, ok := strings.Cut(value, "=")
			if !ok || key == "" {
				return termout.Fail(flag+" takes KEY=VALUE", "See `jara-cp mcp help`")
			}
			m := &server.Env
			if flag == "--header" {
				m = &server.Headers
			}
			if *m == nil {
				*m = map[string]string{}
			}
			(*m)[key] = val
		default:
			return termout.Fail("Unknown option "+flag, "See `jara-cp mcp help`")
		}
	}
	if args[0] == "add" {
		r.Command, r.MCP = "mcp-set", &server
	}
	if _, err := Admin(home, r); err != nil {
		return err
	}
	verb := "Removed"
	if args[0] == "add" {
		verb = "Added"
	}
	out := termout.Stdout()
	out.Success("%s the MCP server %s", verb, r.Name)
	out.Hint("Sessions get the change when they next start.")
	return nil
}
