package claudelogin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeClaude draws as Claude Code does: cursor moves for spaces, the link
// as a terminal hyperlink, then reads a code and prints the token.
const fakeClaude = `#!/bin/sh
[ "$1" = setup-token ] || exit 2
printf '\033[?25l\033[1CWelcome\033[1Cto\033[1CClaude\033[1CCode\r\n'
printf '\033]8;id=x;https://claude.ai/oauth/authorize?abc123\007https://claude.ai/oauth/authorize?abc123\033]8;;\007\r\n'
printf 'Paste\033[1Ccode\033[1Chere\033[1Cif\033[1Cprompted\033[1C>\033[1C'
if [ -n "$FAKE_BROWSER_DONE" ]; then
	sleep 0.2
	printf '\r\n\033[32m✓\033[39m Your token: sk-ant-oat01-BROWSERxxxxxxxxxxxxxxxxxxxxxxxx\r\n'
	exit 0
fi
read -r code
if [ "$code" = "good#code" ]; then
	printf '\r\nLong-lived\033[1Cauthentication\033[1Ctoken:\033[1Csk-ant-oat01-ABCdef_ghi-jklmnopqrstuvwxyz0123\r\n'
	exit 0
fi
printf '\r\nOAuth error: invalid code\r\n'
exit 1
`

type scripted struct {
	code string
	link string
}

func (s *scripted) ShowLink(link string) { s.link = link }
func (s *scripted) Code(ctx context.Context) (string, error) {
	if s.code == "" {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return s.code, nil
}

func claudeScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte(fakeClaude), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTheSignInPassesTheCodeAndReturnsTheToken(t *testing.T) {
	p := &scripted{code: "good#code"}
	token, err := SetupToken(context.Background(), claudeScript(t), os.Environ(), p)
	if err != nil {
		t.Fatal(err)
	}
	if p.link != "https://claude.ai/oauth/authorize?abc123" {
		t.Fatalf("link %q", p.link)
	}
	if token != "sk-ant-oat01-ABCdef_ghi-jklmnopqrstuvwxyz0123" {
		t.Fatalf("token %q", token)
	}
}

func TestASignInFinishedInTheBrowserNeedsNoCode(t *testing.T) {
	token, err := SetupToken(context.Background(), claudeScript(t), append(os.Environ(), "FAKE_BROWSER_DONE=1"), &scripted{})
	if err != nil || !strings.HasPrefix(token, "sk-ant-oat01-BROWSER") {
		t.Fatalf("token %q, %v", token, err)
	}
}

func TestAWrongCodeSaysWhatClaudeSaid(t *testing.T) {
	_, err := SetupToken(context.Background(), claudeScript(t), os.Environ(), &scripted{code: "bad"})
	if err == nil || !strings.Contains(err.Error(), "invalid code") {
		t.Fatalf("error %v", err)
	}
}

func TestPlainTurnsCursorMovesIntoSpaces(t *testing.T) {
	if got := Plain("Paste\x1b[1Ccode\x1b[3Chere\x1b[0m\r"); got != "Paste code   here" {
		t.Fatalf("%q", got)
	}
}
