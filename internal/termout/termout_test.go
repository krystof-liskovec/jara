package termout

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestFailedPlain(t *testing.T) {
	var b strings.Builder
	cause := errors.New("connection refused")
	err := fmt.Errorf("the launcher needs the control plane: %w",
		Wrap(cause, "The daemon is not running", "Start it with `jara daemon install`"))
	Plain(&b).Failed(err)
	want := "✗ The launcher needs the control plane: the daemon is not running: connection refused.\n\n  Start it with jara daemon install\n"
	if b.String() != want {
		t.Fatalf("got %q, want %q", b.String(), want)
	}
	if !errors.Is(err, cause) {
		t.Fatal("the cause no longer matches")
	}
	b.Reset()
	Plain(&b).Failed(Usage("jara join CODE"))
	if b.String() != "✗ Usage: jara join CODE\n" {
		t.Fatalf("usage: %q", b.String())
	}
}

func TestTableAligns(t *testing.T) {
	var b strings.Builder
	p := &Printer{w: &b, color: true}
	table := p.Table("NAME", "STATE")
	table.Row(p.Paint(Green, "build-1"), "online")
	table.Row("x", "`offline`")
	table.Flush()
	lines := strings.Split(strings.TrimSpace(escapes.ReplaceAllString(b.String(), "")), "\n")
	want := []string{"NAME     STATE", "build-1  online", "x        `offline`"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", lines)
	}
}
