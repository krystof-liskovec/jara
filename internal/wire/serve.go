package wire

// A client may also serve as a worker, when its owner turns it on there
// (jara client serve on): any workspace may then run on it when someone
// picks it, new workspaces may start in its folders, and the owner reaches
// its shell and ports. Automatic placement and failover still skip it.
const (
	MethodMachineServes = "machine.serves" // client → CP, notification: ServesParams
	MethodFoldersList   = "folders.list"   // CP → serving client: the folders it offers
	MethodFolderAdd     = "folder.add"     // CP → serving client: add one of them
)

// CapabilityServes is the hello capability of a serving client.
const CapabilityServes = "serves"

// ServesParams says whether a client serves as a worker.
type ServesParams struct {
	Serves bool `json:"serves"`
}

// FolderInfo is a folder a serving client offers: a Git checkout under its
// owner's home, or one it already added (Workspace is then its name).
type FolderInfo struct {
	Path      string `json:"path"`
	Workspace string `json:"workspace,omitempty"`
}

// FolderAddParams adds one of the folders a serving client offers.
type FolderAddParams struct {
	Path string `json:"path"`
}

// FolderAddResult is the workspace the folder became.
type FolderAddResult struct {
	Workspace string `json:"workspace"`
	Name      string `json:"name"`
}
