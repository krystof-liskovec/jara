package wire

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func linkPair(t *testing.T) (*Session, *Session) {
	t.Helper()
	a, b := net.Pipe()
	client, err := Client(a)
	if err != nil {
		t.Fatal(err)
	}
	server, err := Server(b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close(); server.Close() })
	return client, server
}

func TestStreamsCarryHeadersAndRefusals(t *testing.T) {
	client, server := linkPair(t)
	go func() {
		for {
			in, err := server.Accept()
			if err != nil {
				return
			}
			if in.Type == "refused" {
				in.Refuse(Errorf(ReasonNotPermitted, "no"))
				continue
			}
			var h struct {
				Type, Echo string
			}
			_ = in.Decode(&h)
			_ = in.Accept()
			_, _ = in.Write([]byte(h.Echo))
			in.Close()
		}
	}()
	stream, err := client.Open(map[string]string{"type": "echo", "echo": "payload"})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(stream)
	if string(data) != "payload" {
		t.Fatalf("payload %q", data)
	}
	if _, err = client.Open(map[string]string{"type": "refused"}); ReasonOf(err) != ReasonNotPermitted {
		t.Fatalf("refusal: %v", err)
	}
	if _, err = client.Open(map[string]string{"no": "type"}); err == nil {
		t.Fatal("opened a stream without a type")
	}
}

func TestRPCCallsNotificationsAndCompression(t *testing.T) {
	client, server := linkPair(t)
	notes := make(chan string, 10)
	go func() {
		in, err := server.Accept()
		if err != nil {
			return
		}
		_ = in.Accept()
		NewConn(in, func(_ context.Context, method string, params json.RawMessage, note bool) (any, error) {
			if note {
				var s string
				_ = json.Unmarshal(params, &s)
				notes <- s
				return nil, nil
			}
			switch method {
			case "echo":
				var s string
				_ = json.Unmarshal(params, &s)
				return s, nil
			case "fail":
				return nil, Errorf(ReasonStaleEpoch, "stale")
			}
			return nil, &Error{Code: CodeMethodNotFound, Message: "unknown"}
		})
	}()
	stream, err := client.Open(ControlHeader{Type: StreamControl})
	if err != nil {
		t.Fatal(err)
	}
	conn := NewConn(stream, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	big := strings.Repeat("compressible ", 10000)
	var got string
	if err = conn.Call(ctx, "echo", big, &got); err != nil || got != big {
		t.Fatalf("echo: %v (%d bytes back)", err, len(got))
	}
	if err = conn.Call(ctx, "fail", nil, nil); ReasonOf(err) != ReasonStaleEpoch {
		t.Fatalf("fail: %v", err)
	}
	if err = conn.Call(ctx, "missing", nil, nil); err == nil {
		t.Fatal("unknown method answered")
	}
	for _, s := range []string{"one", "two", "three"} {
		if err = conn.Notify("note", s); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"one", "two", "three"} {
		if got := <-notes; got != want {
			t.Fatalf("notification order: got %q, want %q", got, want)
		}
	}
	client.Close()
	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("connection did not end with the link")
	}
	if err = conn.Call(context.Background(), "echo", "x", nil); err == nil {
		t.Fatal("call on a closed link succeeded")
	}
}

func TestNegotiate(t *testing.T) {
	if v, limited, err := Negotiate(1, 1, 1); err != nil || v != LinkVersion || limited {
		t.Fatalf("same version: %d %v %v", v, limited, err)
	}
	if v, _, err := Negotiate(1, LinkVersion+5, 1); err != nil || v != LinkVersion {
		t.Fatalf("newer machine that still speaks ours: %d %v", v, err)
	}
	if _, _, err := Negotiate(LinkVersion+1, LinkVersion+2, 1); ReasonOf(err) != ReasonNotPermitted {
		t.Fatalf("machine newer than the CP: %v", err)
	}
	if _, _, err := Negotiate(0, 0, 1); err == nil {
		t.Fatal("accepted version 0")
	}
	// A control plane that needs a newer link still serves an old machine,
	// at the machine's version, in limited mode.
	if v, limited, err := Negotiate(1, 1, LinkVersion+1); err != nil || !limited || v != 1 {
		t.Fatalf("an old machine: %d %v %v", v, limited, err)
	}
}

func TestOlderVersion(t *testing.T) {
	for _, c := range []struct {
		a, b  string
		older bool
	}{{"0.9.0", "0.10.0", true}, {"1.2.3", "1.2.3", false}, {"2.1.350", "2.1.349", false}, {"unknown", "1.0.0", false}, {"1.0.0-beta.1", "1.0.1", true}} {
		if got := OlderVersion(c.a, c.b); got != c.older {
			t.Errorf("OlderVersion(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

// Only the machine's end pings; the control plane watches heartbeats.
func TestOnlyTheMachinePings(t *testing.T) {
	if c := muxConfig(true); !c.EnableKeepAlive || c.KeepAliveInterval+c.ConnectionWriteTimeout > time.Minute {
		t.Fatalf("the machine's end: keepalive %v every %s, timeout %s", c.EnableKeepAlive, c.KeepAliveInterval, c.ConnectionWriteTimeout)
	}
	if muxConfig(false).EnableKeepAlive {
		t.Fatal("the control plane's end pings")
	}
}
