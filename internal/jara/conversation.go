package jara

// Conversation is one entry of the agent's thread/list, as /resume shows it.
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
