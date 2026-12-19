package wire

import (
	"bytes"
	"io"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// A release stream carries the artifact as it is (an older control plane)
// or compressed; the reader gives the artifact either way.
func TestReleaseReaderTakesRawOrCompressed(t *testing.T) {
	artifact := append([]byte("\x7fELF"), bytes.Repeat([]byte("jara "), 10000)...)
	var compressed bytes.Buffer
	encoder, _ := zstd.NewWriter(&compressed)
	_, _ = encoder.Write(artifact)
	_ = encoder.Close()
	if compressed.Len() >= len(artifact)/10 {
		t.Fatalf("compressed to %d of %d bytes", compressed.Len(), len(artifact))
	}
	for name, sent := range map[string][]byte{"raw": artifact, "zstd": compressed.Bytes(), "empty": nil} {
		r, err := ReleaseReader(bytes.NewReader(sent))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		want := artifact
		if sent == nil {
			want = nil
		}
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: read %d bytes (%v), want %d", name, len(got), err, len(want))
		}
	}
}
