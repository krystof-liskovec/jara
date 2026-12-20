package machine

import (
	"context"
	"encoding/json"
	"net"
	"time"

	"krystof.liskovec/jara/internal/wire"
)

// localLinkedAs asks the process holding the link which machine it links
// as. Its socket stays up until the link has handed its sessions over.
const localLinkedAs = "jara/linked-as"

// How long jara join --replace waits for the running link to hand the previous
// join's sessions over, and how often it looks; tests shorten them.
var (
	handoverTimeout = 2 * time.Minute
	handoverPoll    = 300 * time.Millisecond
)

type linkedAs struct {
	MachineID string `json:"machine_id"`
}

func answerLinkedAs(conn net.Conn, machineID string) {
	_ = wire.WriteJSONLine(conn, map[string]any{"result": linkedAs{MachineID: machineID}})
}

// linkedMachine is the machine the link in dir runs as: "" when no link
// runs, or when its daemon is too old to say.
func linkedMachine(dir string) string {
	raw, err := wire.AskSocket(socketPath(dir), map[string]string{"action": localLinkedAs}, 5*time.Second)
	var answer linkedAs
	if err != nil || raw == nil || json.Unmarshal(raw, &answer) != nil {
		return ""
	}
	return answer.MachineID
}

// awaitHandover waits until no link runs as machine id in dir any more: a
// client's daemon or a worker follows the new join, and ends the previous
// link by handing its sessions over to the previous control plane's
// workers. It
// reports whether it waited, and whether it gave up first.
func awaitHandover(ctx context.Context, dir, id string, say func(string)) (waited, gaveUp bool) {
	if linkedMachine(dir) != id {
		return false, false
	}
	say("Waiting for the running link to hand this machine's sessions over to the previous control plane…")
	deadline := time.Now().Add(handoverTimeout)
	for linkedMachine(dir) == id {
		if time.Now().After(deadline) {
			return true, true
		}
		select {
		case <-ctx.Done():
			return true, true
		case <-time.After(handoverPoll):
		}
	}
	return true, false
}
