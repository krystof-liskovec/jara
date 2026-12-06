package agentrouter

import "encoding/json"

// listThreads answers thread/list with Codex's page, listing routed
// conversations once as themselves. They are prepended to the first page
// only; later pages, asked for with a cursor, just leave out the agent
// threads behind them.
func (r *agentRouter) listThreads(id json.RawMessage, params json.RawMessage) error {
	var request struct {
		Cursor *string `json:"cursor"`
	}
	_ = json.Unmarshal(params, &request)
	first := request.Cursor == nil || *request.Cursor == ""
	return r.callCodex(codexCall{uiID: id, method: "thread/list", callback: func(result, failure json.RawMessage) {
		if failure == nil {
			result = r.mergeThreadList(result, first)
		}
		r.send(rpcMessage{ID: id, Result: result, Error: failure})
	}}, params)
}

func (r *agentRouter) mergeThreadList(result json.RawMessage, first bool) json.RawMessage {
	var page map[string]json.RawMessage
	if json.Unmarshal(result, &page) != nil {
		return result
	}
	var data []map[string]any
	if json.Unmarshal(page["data"], &data) != nil {
		return result
	}
	var merged []map[string]any
	if first || r.routedBackends == nil {
		r.routedBackends = map[string]bool{}
		for _, thread := range ListThreads() {
			for _, segment := range thread.Segments {
				r.routedBackends[segment.BackendID] = true // listed once, as the routed conversation
			}
			if first {
				merged = append(merged, map[string]any{"id": thread.ID, "name": "", "preview": thread.Preview(), "cwd": thread.CWD,
					"updatedAt": thread.Updated, "createdAt": thread.Created, "status": map[string]string{"type": "notLoaded"}})
			}
		}
	}
	for _, entry := range data {
		if id, _ := entry["id"].(string); !r.routedBackends[id] {
			merged = append(merged, entry)
		}
	}
	if merged == nil {
		merged = []map[string]any{}
	}
	page["data"], _ = json.Marshal(merged)
	out, err := json.Marshal(page)
	if err != nil {
		return result
	}
	return out
}
