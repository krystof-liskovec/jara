package jara

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"krystof.liskovec/jara/internal/checkpoint"
)

// The session's side of /compare: it records the tree a worktree starts
// from, gives what changed since as a patch, and applies the patch chosen
// to the workspace it started from, as uncommitted changes.

const (
	chatCompareBaseMethod  = "jara/compare/base"
	chatComparePatchMethod = "jara/compare/patch"
	chatCompareApplyMethod = "jara/compare/apply"
	chatComparePatchLimit  = 16 << 20
)

func chatCompareRequest(method string) bool {
	return method == chatCompareBaseMethod || method == chatComparePatchMethod || method == chatCompareApplyMethod
}

type chatComparePatch struct {
	Patch string              `json:"patch,omitempty"`
	Stat  checkpoint.DiffStat `json:"stat"`
	How   string              `json:"how,omitempty"` // apply: how it applied
	// Conflicts are the files the three-way merge left markers in.
	Conflicts []string `json:"conflicts,omitempty"`
}

// answerChatCompare answers a compare request off the client's reader:
// Git may take a while on a large checkout.
func answerChatCompare(client *chatDaemonClient, id json.RawMessage, method string, params json.RawMessage, cwd string) {
	go func() {
		result, err := handleChatCompare(method, params, cwd)
		response := map[string]any{"id": id, "result": result}
		if err != nil {
			response = map[string]any{"id": id, "error": map[string]any{"code": -32000, "message": err.Error()}}
		}
		if line, marshalErr := json.Marshal(response); marshalErr == nil {
			_ = client.write(line)
		}
	}()
}

func handleChatCompare(method string, params json.RawMessage, cwd string) (any, error) {
	var request struct {
		Base     string `json:"base"`
		StatOnly bool   `json:"statOnly"`
		Patch    string `json:"patch"`
	}
	_ = json.Unmarshal(params, &request)
	switch method {
	case chatCompareBaseMethod:
		tree, _, err := checkpoint.WorkingTree(cwd)
		return map[string]string{"tree": tree}, err
	case chatComparePatchMethod:
		return chatCompareChanges(cwd, request.Base, request.StatOnly)
	default:
		return chatCompareApply(cwd, request.Patch)
	}
}

// chatCompareChanges is what changed in the checkout since tree base:
// commits and uncommitted changes alike.
func chatCompareChanges(cwd, base string, statOnly bool) (chatComparePatch, error) {
	if base == "" {
		return chatComparePatch{}, errors.New("the compare run has no starting point for this worktree")
	}
	tree, _, err := checkpoint.WorkingTree(cwd)
	if err != nil {
		return chatComparePatch{}, err
	}
	var result chatComparePatch
	if result.Stat, err = checkpoint.TreeDiffStat(cwd, base, tree); err != nil || statOnly {
		return result, err
	}
	if result.Patch, err = checkpoint.TreeDiff(cwd, base, tree, true); err != nil {
		return result, err
	}
	if len(result.Patch) > chatComparePatchLimit {
		return chatComparePatch{}, fmt.Errorf("the changes are too large to carry over (%d MiB); merge them with Git instead", len(result.Patch)>>20)
	}
	return result, nil
}

// chatCompareApply applies patch to the checkout's working tree, with a
// three-way merge when it does not apply as it is.
func chatCompareApply(cwd, patch string) (chatComparePatch, error) {
	if strings.TrimSpace(patch) == "" {
		return chatComparePatch{}, errors.New("there are no changes to apply")
	}
	top, err := checkpoint.Git(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return chatComparePatch{}, fmt.Errorf("this workspace is not a Git checkout: %w", err)
	}
	file, err := os.CreateTemp("", "jara-compare-*.patch")
	if err != nil {
		return chatComparePatch{}, err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(patch)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return chatComparePatch{}, err
	}
	result := chatComparePatch{How: "applied"}
	if plain := gitApply(top, file.Name()); plain != nil {
		before := gitUnmerged(top)
		threeWay := gitApply(top, file.Name(), "--3way")
		// Git fails too when it applied everything but left conflicts.
		if threeWay != nil && len(before) == 0 {
			result.Conflicts = gitUnmerged(top)
		}
		if threeWay != nil && len(result.Conflicts) == 0 {
			return chatComparePatch{}, fmt.Errorf("the changes do not apply to this workspace, which changed since: %v", threeWay)
		}
		result.How = "merged three-way"
	}
	return result, nil
}

// gitUnmerged lists the files with conflicts in the checkout.
func gitUnmerged(dir string) []string {
	out, err := checkpoint.Git(dir, "-c", "core.quotepath=off", "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	return strings.FieldsFunc(out, func(r rune) bool { return r == '\n' })
}

func gitApply(dir, patch string, extra ...string) error {
	args := append([]string{"-C", dir, "apply", "--whitespace=nowarn"}, extra...)
	cmd := exec.Command("git", append(args, patch)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if text := strings.TrimSpace(stderr.String()); text != "" {
			return errors.New(text)
		}
		return err
	}
	return nil
}
