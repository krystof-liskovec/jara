package wire

// A session's agent looks at the other workspaces of its repository and
// takes over their changes. Only the machine running Workspace may ask.
const (
	MethodSiblings       = "siblings.list"    // machine → CP; answers controlplane.SiblingFiles of each
	MethodSiblingChanges = "siblings.changes" // machine → CP; answers controlplane.SiblingChanges
)

// SiblingsParams names the asking workspace and, with
// MethodSiblingChanges, the other one or its machine.
type SiblingsParams struct {
	Workspace string `json:"workspace"`
	Name      string `json:"name,omitempty"`
}
