package agentrouter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"krystof.liskovec/jara/internal/fsutil"
	"krystof.liskovec/jara/internal/protocol"
	"krystof.liskovec/jara/internal/textutil"
)

// Default models live in each agent's own configuration, so Jara, Codex
// terminals, and Claude Code terminals on the host agree on them: Codex's
// config.toml `model` and Claude Code's settings.json `model`.

// startAgent picks the agent and model for a new conversation: the host
// default model decides unless an agent was chosen explicitly, and an agent
// without a login gives way to one with.
func (r *agentRouter) startAgent() (agent, model string) {
	prefs := LoadModelPrefs()
	fallback := r.availableAgent(r.defaultAgent)
	if prefs.Default == "" {
		return fallback, ""
	}
	preferred := protocol.AgentForModel(prefs.Default)
	if r.agentExplicit && preferred != r.defaultAgent || r.availableAgent(preferred) != preferred {
		return fallback, ""
	}
	return preferred, prefs.Default
}

func withJSONField(params json.RawMessage, key string, value any) json.RawMessage {
	fields := map[string]any{}
	_ = json.Unmarshal(params, &fields)
	fields[key] = value
	out, err := json.Marshal(fields)
	if err != nil {
		return params
	}
	return out
}

func (r *agentRouter) getDefaultModels(id json.RawMessage, params json.RawMessage) error {
	var request struct {
		CWD string `json:"cwd"`
	}
	_ = json.Unmarshal(params, &request)
	if !r.codexAccountRead {
		// Which agents have a login decides where new conversations start.
		read, _ := json.Marshal(map[string]bool{"refreshToken": false})
		return r.callCodex(codexCall{method: "account/read", callback: func(result, failure json.RawMessage) {
			r.noteCodexAccount(result, failure)
			r.codexAccountRead = true
			if err := r.getDefaultModels(id, params); err != nil {
				r.fail(id, err.Error())
			}
		}}, read)
	}
	prefs := LoadModelPrefs()
	agent, _ := r.startAgent()
	result := protocol.DefaultModels{Agent: agent, Claude: claudeDefaultModel(), Default: prefs.Default, Fallback: prefs.Fallback}
	readParams, _ := json.Marshal(map[string]any{"cwd": request.CWD})
	return r.callCodex(codexCall{method: "config/read", callback: func(config, _ json.RawMessage) {
		var read struct {
			Config struct {
				Model string `json:"model"`
			} `json:"config"`
		}
		if json.Unmarshal(config, &read) == nil && read.Config.Model != "" {
			result.Codex = read.Config.Model
			r.reply(id, result)
			return
		}
		// Without a configured model Codex uses its catalog default.
		listParams, _ := json.Marshal(map[string]any{"limit": protocol.ModelPageSize, "includeHidden": false})
		_ = r.callCodex(codexCall{method: "model/list", callback: func(list, _ json.RawMessage) {
			var page struct {
				Data []protocol.CodexModel `json:"data"`
			}
			_ = json.Unmarshal(list, &page)
			for _, model := range page.Data {
				if model.IsDefault {
					result.Codex = textutil.FirstNonEmpty(model.Model, model.ID)
					break
				}
			}
			r.reply(id, result)
		}}, listParams)
	}}, readParams)
}

func (r *agentRouter) setDefaultModel(id json.RawMessage, params json.RawMessage) error {
	var request struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(params, &request)
	if !protocol.ValidModelID(request.Model) {
		r.fail(id, "choose a listed model or a valid model ID")
		return nil
	}
	request.Model = resolveClaudeDefault(request.Model)
	saved := func() {
		prefs := LoadModelPrefs()
		prefs.Default = request.Model
		if err := saveModelPrefs(prefs); err != nil {
			r.fail(id, "could not save the default model: "+err.Error())
			return
		}
		r.agentExplicit = false // the new default now decides new conversations
		r.reply(id, map[string]any{"model": request.Model})
	}
	if protocol.AgentForModel(request.Model) == protocol.AgentClaude {
		if err := writeClaudeDefaultModel(protocol.ClaudeCLIModel(request.Model)); err != nil {
			r.fail(id, "could not save Claude Code's default model: "+err.Error())
			return nil
		}
		saved()
		return nil
	}
	writeParams, _ := json.Marshal(map[string]any{"keyPath": "model", "value": request.Model, "mergeStrategy": "replace"})
	return r.callCodex(codexCall{method: "config/value/write", callback: func(_, failure json.RawMessage) {
		if failure != nil {
			r.fail(id, "could not save Codex's default model: "+rpcErrorText(failure))
			return
		}
		saved()
	}}, writeParams)
}

// setFallbackModel saves the model that takes over at a usage limit; an
// empty model turns the fallback off.
func (r *agentRouter) setFallbackModel(id json.RawMessage, params json.RawMessage) error {
	var request struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(params, &request)
	if request.Model != "" && !protocol.ValidModelID(request.Model) {
		r.fail(id, "choose a listed model or a valid model ID")
		return nil
	}
	request.Model = resolveClaudeDefault(request.Model)
	prefs := LoadModelPrefs()
	prefs.Fallback = request.Model
	if err := saveModelPrefs(prefs); err != nil {
		r.fail(id, "could not save the fallback model: "+err.Error())
		return nil
	}
	r.reply(id, map[string]any{"model": request.Model})
	return nil
}

func claudeSettingsPath() string {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".claude")
	}
	return filepath.Join(dir, "settings.json")
}

// claudeDefaultModel names the Claude model new Claude conversations use:
// Claude Code's configured model, else Jara's base model.
func claudeDefaultModel() string {
	if model := readClaudeDefaultModel(); model != "" {
		return protocol.ClaudeModelPrefix + model
	}
	return protocol.ClaudeBaseModel
}

// resolveClaudeDefault replaces the retired "Claude Code default" entry with
// the model it stood for, so Jara always names the model it runs.
func resolveClaudeDefault(model string) string {
	if model == protocol.LegacyClaudeDefaultModel {
		return claudeDefaultModel()
	}
	return model
}

func readClaudeDefaultModel() string {
	data, err := os.ReadFile(claudeSettingsPath())
	if err != nil {
		return ""
	}
	var settings struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(data, &settings) != nil || !protocol.ValidModelID(protocol.ClaudeModelPrefix+settings.Model) {
		return ""
	}
	return settings.Model
}

// writeClaudeDefaultModel sets or, for an empty model, removes the `model`
// key while preserving every other Claude Code setting.
func writeClaudeDefaultModel(model string) error {
	path := claudeSettingsPath()
	settings := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(strings.TrimSpace(string(data))) > 0 {
		if err = json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("%s is not valid JSON: %w", path, err)
		}
	}
	if model == "" {
		delete(settings, "model")
	} else {
		settings["model"], _ = json.Marshal(model)
	}
	encoded, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return fsutil.ReplaceFile(path, append(encoded, '\n'))
}
