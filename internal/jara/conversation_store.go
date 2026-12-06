package jara

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Conversation is independent of terminal transport and can support more agents.
type Conversation struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Preview string `json:"preview"`
	CWD     string `json:"cwd"`
	Updated int64  `json:"updatedAt"`
	Created int64  `json:"createdAt"`
	Agent   string `json:"-"`
	Routed  bool   `json:"-"` // kept by the agent router, not a provider backend
	Status  struct {
		Type string `json:"type"`
	} `json:"status"`
}

type conversationProvider interface {
	Name() string
	List(context.Context) ([]Conversation, error)
}
type codexConversations struct{ binary string }

func (codexConversations) Name() string { return "Codex" }
func conversationProviders() []conversationProvider {
	return []conversationProvider{codexConversations{}, routedConversations{}}
}

// Use Codex's documented metadata API rather than parsing private rollout files.
func (provider codexConversations) List(ctx context.Context) ([]Conversation, error) {
	binary := provider.binary
	if binary == "" {
		binary = "/usr/local/bin/codex"
	}
	server, err := startCodexOneShot(ctx, binary)
	if err != nil {
		return nil, err
	}
	defer server.close()
	request := server.request
	var all []Conversation
	cursor := ""
	seen := map[string]bool{}
	for {
		params := map[string]any{"limit": 100, "sortKey": "updated_at", "sourceKinds": []string{"cli", "vscode", "exec", "appServer"}}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Data []Conversation `json:"data"`
			Next *string        `json:"nextCursor"`
		}
		if err = request("thread/list", params, &page); err != nil {
			return all, err
		}
		for _, c := range page.Data {
			if !seen[c.ID] {
				c.Agent = "Codex"
				all = append(all, c)
				seen[c.ID] = true
			}
		}
		if page.Next == nil || *page.Next == "" {
			break
		}
		if *page.Next == cursor {
			return all, fmt.Errorf("Codex returned a repeated history cursor")
		}
		cursor = *page.Next
	}
	return all, nil
}

func loadConversations() ([]Conversation, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return listConversations(ctx, conversationProviders())
}

func listConversations(ctx context.Context, providers []conversationProvider) ([]Conversation, error) {
	var all []Conversation
	var failures []error
	for _, provider := range providers {
		threads, err := provider.List(ctx)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", provider.Name(), err))
		}
		for i := range threads {
			if threads[i].Agent == "" {
				threads[i].Agent = provider.Name()
			}
		}
		all = append(all, threads...)
	}
	return hideRoutedSegments(all), errors.Join(failures...)
}
