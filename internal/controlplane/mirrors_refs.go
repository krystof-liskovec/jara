package controlplane

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// A push to a mirror begins with receive-pack listing every ref the mirror
// has, about 120 bytes each, and a mirror keeps every checkpoint younger
// than 30 days: thousands, so hundreds of kilobytes before each push of a
// few. The control plane passes on only the newest advertisedCheckpoints
// checkpoint refs (and any other ref). A machine pushes a checkpoint under
// a new name and builds on a recent one, so it still sends only what the
// mirror lacks; were its base not listed, it would send more, never less.
// Fetches use protocol v2 instead, which lists only the refs asked for.
const advertisedCheckpoints = 20

// advertisedRefs names the workspace's newest checkpoint refs.
func (s *Server) advertisedRefs(ctx context.Context, workspace string) map[string]bool {
	keep := map[string]bool{}
	list, err := s.store.Checkpoints(ctx, workspace, advertisedCheckpoints)
	if err != nil {
		s.log.Printf("list the checkpoints of %s: %v", workspace, err)
	}
	for _, c := range list {
		keep[c.Ref] = true
	}
	return keep
}

// relayReceivePack copies receive-pack's output to w, leaving out of its
// ref advertisement the checkpoint refs keep does not name.
func relayReceivePack(r io.Reader, w io.Writer, keep map[string]bool) error {
	in := bufio.NewReaderSize(r, 64<<10)
	out := bufio.NewWriterSize(w, 64<<10)
	if err := filterAdvertisement(in, out, func(ref string) bool {
		return keep[ref] || !strings.Contains(ref, "/checkpoints/")
	}); err != nil {
		return err
	}
	if err := out.Flush(); err != nil {
		return err
	}
	_, err := io.Copy(w, in)
	return err
}

// filterAdvertisement copies a protocol v0 ref advertisement, up to and
// including its flush packet, keeping the refs keep accepts. The
// capabilities ride on the first ref line, so they move to the first one
// kept, or to a "capabilities^{}" line when none is.
func filterAdvertisement(in *bufio.Reader, out io.Writer, keep func(string) bool) error {
	first := true
	var caps, zero string
	wrote := false
	for {
		payload, flush, err := readPacket(in)
		if err != nil {
			return err
		}
		if flush {
			if !wrote && caps != "" {
				writePacket(out, zero+" capabilities^{}\x00"+caps)
			}
			_, err = io.WriteString(out, "0000")
			return err
		}
		line := strings.TrimSuffix(string(payload), "\n")
		if first && strings.HasPrefix(line, "version ") {
			writePacket(out, string(payload))
			continue
		}
		oid, rest, isRef := strings.Cut(line, " ")
		if first {
			first = false
			rest, caps, _ = strings.Cut(rest, "\x00")
			zero = strings.Repeat("0", len(oid))
		}
		if !isRef || strings.HasPrefix(rest, ".") || rest == "capabilities^{}" || keep(rest) {
			if !wrote && caps != "" {
				rest += "\x00" + caps
			}
			writePacket(out, oid+" "+rest+"\n")
			wrote = true
		}
	}
}

func readPacket(in *bufio.Reader) ([]byte, bool, error) {
	var head [4]byte
	if _, err := io.ReadFull(in, head[:]); err != nil {
		return nil, false, err
	}
	n, err := strconv.ParseUint(string(head[:]), 16, 16)
	if err != nil || n != 0 && n < 4 {
		return nil, false, fmt.Errorf("invalid packet length %q", head[:])
	}
	if n == 0 {
		return nil, true, nil
	}
	payload := make([]byte, n-4)
	_, err = io.ReadFull(in, payload)
	return payload, false, err
}

func writePacket(out io.Writer, payload string) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%04x%s", len(payload)+4, payload)
	_, _ = out.Write(b.Bytes())
}
