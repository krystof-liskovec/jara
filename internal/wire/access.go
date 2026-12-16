package wire

// Access streams reach a worker's shell and ports. A client or the owner
// opens one to the CP naming the worker; the CP checks and audits it, then
// opens the same stream, without Worker, on the worker's link.
const (
	StreamShell   = "shell"
	StreamForward = "forward"
)

// ShellHeader opens a login shell in a pseudo-terminal of the given size.
// The opener then sends frames (see internal/access); the worker sends the
// terminal's output as it is.
type ShellHeader struct {
	Type   string `json:"type"` // StreamShell
	Worker string `json:"worker,omitempty"`
	Rows   uint16 `json:"rows"`
	Cols   uint16 `json:"cols"`
	Term   string `json:"term,omitempty"`
}

// ForwardHeader connects to a TCP port on the worker's loopback interface.
type ForwardHeader struct {
	Type   string `json:"type"` // StreamForward
	Worker string `json:"worker,omitempty"`
	Port   int    `json:"port"`
}
