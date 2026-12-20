package jara

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStatusPanelTabsAndReports(t *testing.T) {
	term, wire := newTestChatTerminal(t)
	u := term.u
	u.effectiveModel = "gpt-x"
	typeChatKeys(t, term, "/usage\r")
	if term.info == nil || chatInfoTabs[term.info.tab].key != "usage" || !u.infoPanel {
		t.Fatalf("/usage opens the panel on its tab: %+v", term.info)
	}
	// The usage answer fills the tab instead of the transcript.
	if !strings.Contains(wire.String(), `"method":"`+chatUsageMethod+`"`) {
		t.Fatalf("no usage request: %s", wire.String())
	}
	var failed appMessage
	_ = json.Unmarshal([]byte(`{"error":{"message":"no logins lent"}}`), &failed)
	u.acceptChatUsage(failed)
	if view := term.infoView(); !strings.Contains(view.Text, "no logins lent") {
		t.Fatalf("usage tab: %q", view.Text)
	}
	frame := renderChatView(chatViewModel{Info: term.infoView()}, 100, 30, menuPalette{}, false)
	if text := strings.Join(frame.Lines, "\n"); !strings.Contains(text, "[Usage]") || !strings.Contains(text, "no logins lent") {
		t.Fatalf("panel:\n%s", text)
	}
	typeChatKeys(t, term, "\x1b[D") // Left: back to Context
	if view := term.infoView(); view.Tab != 1 {
		t.Fatalf("Left steps back a tab: %d", view.Tab)
	}
	typeChatKeys(t, term, "1")
	if view := term.infoView(); view.Tab != 0 || !strings.Contains(view.Text, "gpt-x") {
		t.Fatalf("1 opens Status, which follows the session: %+v", view)
	}
	typeChatKeys(t, term, "\x1b\x1b")
	if term.info != nil || u.infoPanel {
		t.Fatal("Escape closes the panel")
	}
}
