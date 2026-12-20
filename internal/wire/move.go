package wire

// Moving a client's folders to another control plane (jara join --replace):
// the previous control plane exports each workspace whose folder is on the
// client, the client leaves it with those workspaces named, and the new
// control plane imports them, the folder becoming the first checkpoint.
const (
	// FeatureWorkspaceMove: the control plane exports and imports
	// workspaces, and removes the moved ones when their client leaves.
	FeatureWorkspaceMove = "workspace-move"
	// UIExport streams workspace UIHeader.Workspace, which must be at home
	// on the asking client, as JSON lines, and closes. The client keeps them
	// as they are for UIImport.
	UIExport = "export"
	// UIImport reads the lines of a UIExport after the header, creates the
	// workspace with its conversations at home on the asking client, and
	// lends the client its lease for the first checkpoint, as UIAdd does
	// (answer: AddResult, then UICommit). Epoch 0 says it was imported
	// before.
	UIImport = "import"
)

// LeaveParams are machine.leave's: the workspaces the leaving client takes
// along, and the machine it joined as next.
type LeaveParams struct {
	Workspaces []string `json:"workspaces,omitempty"`
	// NewMachine is the machine's ID on the control plane it joined next:
	// when that is this one again, its workspaces stay and change home.
	NewMachine string `json:"new_machine,omitempty"`
}

// LeaveResult says what became of LeaveParams.Workspaces: removed from
// this control plane (Moved), or kept at home on NewMachine (Rehomed).
// Others stay as they were.
type LeaveResult struct {
	Moved   []string `json:"moved,omitempty"`
	Rehomed []string `json:"rehomed,omitempty"`
}
