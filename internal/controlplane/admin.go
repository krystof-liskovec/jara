package controlplane

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"os/user"
	"strings"
	"time"

	"krystof.liskovec/jara/internal/cpstore"
	"krystof.liskovec/jara/internal/sshkey"
	"krystof.liskovec/jara/internal/usage"
	"krystof.liskovec/jara/internal/wire"
)

// AdminRequest is an owner's command, sent by `jara-cp …` on this host.
type AdminRequest struct {
	Command string          `json:"command"`
	Target  string          `json:"target,omitempty"`
	Role    string          `json:"role,omitempty"`
	Name    string          `json:"name,omitempty"`
	Labels  []string        `json:"labels,omitempty"`
	TTL     int64           `json:"ttl,omitempty"` // seconds
	Key     string          `json:"key,omitempty"`
	Value   string          `json:"value,omitempty"`
	Origin  string          `json:"origin,omitempty"`
	Branch  string          `json:"branch,omitempty"`
	On      string          `json:"on,omitempty"` // a machine
	Prompt  string          `json:"prompt,omitempty"`
	MCP     *wire.MCPServer `json:"mcp,omitempty"`
	Path    string          `json:"path,omitempty"` // a folder on a machine
}

// AdminAnswer carries a command's result or error.
type AdminAnswer struct {
	Error         string                  `json:"error,omitempty"`
	Code          string                  `json:"code,omitempty"`
	Invite        *cpstore.Invite         `json:"invite,omitempty"`
	Invites       []cpstore.Invite        `json:"invites,omitempty"`
	Lent          []cpstore.Lent          `json:"lent,omitempty"`
	MCP           []cpstore.MCPEntry      `json:"mcp,omitempty"`
	Machines      []MachineStatus         `json:"machines,omitempty"`
	Keys          []cpstore.ClientKey     `json:"keys,omitempty"`
	Hits          []cpstore.SearchHit     `json:"hits,omitempty"`
	Audit         []cpstore.AuditEntry    `json:"audit,omitempty"`
	Credentials   []cpstore.Credential    `json:"credentials,omitempty"`
	Value         string                  `json:"value,omitempty"`
	Workspaces    []WorkspaceStatus       `json:"workspaces,omitempty"`
	Reply         string                  `json:"reply,omitempty"` // the agent's answer to a prompt
	Conversations []cpstore.Conversation  `json:"conversations,omitempty"`
	Events        []cpstore.Event         `json:"events,omitempty"`
	Releases      []cpstore.Release       `json:"releases,omitempty"`
	Updates       []cpstore.MachineUpdate `json:"updates,omitempty"`
	Usage         *usage.Report           `json:"usage,omitempty"`
	Folders       []wire.FolderInfo       `json:"folders,omitempty"`
	Siblings      map[string][]Sibling    `json:"siblings,omitempty"` // by workspace ID
	Changes       *SiblingChanges         `json:"changes,omitempty"`
}

// MachineStatus is a machine and whether it is linked now.
type MachineStatus struct {
	cpstore.Machine
	Linked bool `json:"linked"`
	Serves bool `json:"serves,omitempty"` // a linked client that serves as a worker
	// AgentsFailure is why the machine's last agent install failed; it
	// keeps the versions before.
	AgentsFailure string `json:"agents_failure,omitempty"`
}

// Settings the owner may change.
var settings = map[string]string{
	"address":         "addresses machines reach this control plane at, comma-separated host:port",
	"ssh-user":        "the SSH user machines log in as (default: the user running jara cp serve)",
	"git-name":        "the name sessions' commits carry (default: each machine's own Git setting)",
	"git-email":       "the email sessions' commits carry (default: each machine's own Git setting)",
	"codex-version":   "pin the Codex version every machine runs, e.g. 0.180.0 (default: the newest, updated by itself)",
	"claude-version":  "pin the Claude Code version every machine runs, e.g. 2.1.350 (default: the newest, updated by itself)",
	"update-parallel": "how many workers update at once (default 1)",
}

const (
	// A search reads conversation logs for at most searchTime and lists
	// at most searchLimit conversations.
	searchTime       = 20 * time.Second
	searchLimit      = 50
	defaultInviteTTL = 15 * time.Minute
	maxInviteTTL     = time.Hour
)

func (s *Server) serveAdmin(ctx context.Context, conn net.Conn, raw json.RawMessage) {
	defer conn.Close()
	var r AdminRequest
	answer := AdminAnswer{}
	if err := json.Unmarshal(raw, &r); err != nil {
		answer.Error = "invalid request"
	} else if err = s.admin(ctx, r, &answer); err != nil {
		answer.Error = err.Error()
	}
	_ = wire.WriteJSONLine(conn, answer)
}

func (s *Server) admin(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	switch r.Command {
	case "invite":
		return s.invite(ctx, r, a)
	case "invites":
		invites, err := s.store.Invites(ctx)
		a.Invites = append(invites, s.pairingInvite()...)
		return err
	case "invite-cancel":
		if r.Target == pairingID && s.cancelPairing() {
			return nil
		}
		return notFound(s.store.CancelInvite(ctx, r.Target, "owner"), "invitation", r.Target)
	case "machines":
		machines, err := s.store.Machines(ctx)
		online := s.online()
		for _, m := range machines {
			status := MachineStatus{Machine: m, Linked: online[m.ID]}
			if l := s.linkOf(m.ID); l != nil {
				status.Serves = m.Role == cpstore.RoleClient && l.serves.Load()
				status.LastSeen = max(status.LastSeen, time.Unix(0, l.lastBeat.Load()).Unix())
				status.AgentsFailure = l.agentsFailureOf()
			}
			a.Machines = append(a.Machines, status)
		}
		return err
	case "revoke":
		m, err := s.store.Machine(ctx, r.Target)
		if err != nil {
			return notFound(err, "machine", r.Target)
		}
		if err = notFound(s.store.Revoke(ctx, m.ID, "owner"), "machine", r.Target); err != nil {
			return err
		}
		s.drop(m.ID, "revoked by the owner")
		a.Lent, err = s.store.LentTo(ctx, m.ID)
		return err
	case "label":
		m, err := s.store.Machine(ctx, r.Target)
		if err != nil {
			return notFound(err, "machine", r.Target)
		}
		return s.store.SetLabels(ctx, m.ID, r.Labels, "owner")
	case "config-get":
		if _, ok := settings[r.Key]; !ok {
			return fmt.Errorf("unknown setting %q", r.Key)
		}
		value, err := s.store.Meta(ctx, r.Key)
		a.Value = value
		return err
	case "config-set":
		if _, ok := settings[r.Key]; !ok {
			return fmt.Errorf("unknown setting %q", r.Key)
		}
		if err := checkSetting(r.Key, r.Value); err != nil {
			return err
		}
		if r.Key == "address" {
			for _, address := range splitList(r.Value) {
				if _, _, err := wire.SplitAddress(address); err != nil {
					return err
				}
			}
		}
		if err := s.store.SetMeta(ctx, r.Key, r.Value, "owner"); err != nil {
			return err
		}
		if r.Key == "address" {
			s.announceAddresses(ctx)
		}
		if strings.HasSuffix(r.Key, "-version") { // fetch the pinned packages now
			go func() {
				if err := s.fetchPinned(context.WithoutCancel(ctx)); err != nil {
					s.log.Printf("agent packages: %v", err)
				}
			}()
		}
		return nil
	case "key-add":
		key, err := sshkey.Normalize(r.Key)
		if err != nil {
			return err
		}
		fingerprint, _ := sshkey.Fingerprint(key)
		kind := r.Role
		if kind == "" {
			kind = "owner"
		}
		return s.store.AddClientKey(ctx, cpstore.ClientKey{Fingerprint: fingerprint, PublicKey: key, Name: r.Name, Kind: kind}, "owner")
	case "key-remove":
		return notFound(s.store.RemoveClientKey(ctx, r.Target, "owner"), "key", r.Target)
	case "search":
		ctx, cancel := context.WithTimeout(ctx, searchTime)
		defer cancel()
		hits, err := s.store.SearchConversations(ctx, r.Value, searchLimit)
		a.Hits = hits
		return err
	case "keys":
		keys, err := s.store.ClientKeys(ctx)
		a.Keys = keys
		return err
	case "usage":
		report := s.usage(ctx)
		a.Usage = &report
		return nil
	case "audit":
		log, err := s.store.AuditLog(ctx, 50)
		a.Audit = log
		return err
	case "credentials", "credential-set", "credential-lease", "credential-remove":
		return s.credentialAdmin(ctx, r, a)
	case "folders", "folder-add":
		return s.folderAdmin(ctx, r, a)
	case "workspace-add", "workspaces", "open", "stop", "workspace-delete", "workspace-branch":
		return s.workspaceAdmin(ctx, r, a)
	case "siblings", "sibling-changes":
		return s.siblingAdmin(ctx, r, a)
	case "conversations", "events":
		return s.conversationAdmin(ctx, r, a)
	case "version", "store-copy", "upgrade":
		return s.upgradeAdmin(ctx, r, a)
	case "gc":
		return s.collectAdmin(ctx, r, a)
	case "agents-update":
		var versions map[string]string
		if r.Key != "" {
			if wire.AgentPackages[r.Key] == "" {
				return fmt.Errorf("unknown agent %q: codex or claude", r.Key)
			}
			versions = map[string]string{r.Key: r.Value}
		}
		message, err := s.updateAgents(ctx, versions, "owner")
		a.Value = message
		return err
	case "update-status":
		st := s.updateStatus()
		a.Value = strings.Join(st.Installing, ",")
		return nil
	case "releases", "release-publish", "release-retry", "release-force":
		return s.releaseAdmin(ctx, r, a)
	case "mcp-set", "mcp-remove", "mcp-list":
		return s.mcpAdmin(ctx, r, a)
	}
	return fmt.Errorf("unknown command %q", r.Command)
}

// invite creates an invitation and its code.
func (s *Server) invite(ctx context.Context, r AdminRequest, a *AdminAnswer) error {
	if r.Role == pairingID {
		return s.openPairing(ctx, r, a)
	}
	if !cpstore.ValidRole(r.Role) {
		return fmt.Errorf("choose --worker or --client")
	}
	if r.Name != "" && !cpstore.NameRE.MatchString(r.Name) {
		return fmt.Errorf("a name uses lowercase letters, digits and dashes")
	}
	ttl := defaultInviteTTL
	if r.TTL > 0 {
		ttl = time.Duration(r.TTL) * time.Second
	}
	if ttl > maxInviteTTL {
		return fmt.Errorf("an invitation lasts at most %s", maxInviteTTL)
	}
	addressText, err := s.store.Meta(ctx, "address")
	if err != nil {
		return err
	}
	addresses := splitList(addressText)
	if len(addresses) == 0 {
		return fmt.Errorf("set the address machines reach this control plane at first: jara-cp config set address HOST[:PORT]")
	}
	sshUser, err := s.store.Meta(ctx, "ssh-user")
	if err != nil {
		return err
	}
	if sshUser == "" {
		current, err := user.Current()
		if err != nil {
			return err
		}
		sshUser = current.Username
	}
	keys, err := hostKeys()
	if err != nil {
		return err
	}
	now := time.Now()
	code := wire.Invite{Secret: make([]byte, 32), Addresses: addresses, User: sshUser, HostKeys: keys,
		Role: r.Role, Name: r.Name, Labels: r.Labels, Expires: now.Add(ttl).Unix()}
	if _, err = rand.Read(code.Secret); err != nil {
		return err
	}
	public := sshkey.Public(code.Key())
	invite := cpstore.Invite{ID: wire.InviteID(public), PublicKey: public, Role: r.Role, Name: r.Name,
		Labels: r.Labels, CreatedAt: now.Unix(), ExpiresAt: code.Expires}
	if err = s.store.CreateInvite(ctx, invite, "owner"); err != nil {
		return err
	}
	a.Code, a.Invite = code.Encode(), &invite
	return nil
}

func notFound(err error, kind, name string) error {
	if err == cpstore.ErrNotFound {
		return fmt.Errorf("no %s %q", kind, name)
	}
	return err
}

func splitList(text string) []string {
	var out []string
	for _, item := range strings.Split(text, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// Admin sends an owner's command to the daemon on this host.
func Admin(home string, r AdminRequest) (AdminAnswer, error) {
	var a AdminAnswer
	raw, _ := json.Marshal(r)
	conn, err := dial(home, request{Op: "admin", Admin: raw})
	if err != nil {
		return a, err
	}
	defer conn.Close()
	if err = json.NewDecoder(conn).Decode(&a); err != nil {
		return a, fmt.Errorf("the control plane did not answer: %w", err)
	}
	if a.Error != "" {
		return a, fmt.Errorf("%s", a.Error)
	}
	return a, nil
}
