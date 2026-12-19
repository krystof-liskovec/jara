package wire

// A machine keeps the addresses it reaches its control plane at. The
// control plane names its current ones in every Welcome and, when the owner
// changes them, in a cp.addresses notification to every linked machine, so
// machines follow a move as long as one old address still reaches it.
const (
	// MethodCPAddresses names the control plane's addresses now (CP →
	// machine, a notification with AddressesParams).
	MethodCPAddresses = "cp.addresses"
)

// AddressesParams carries the control plane's addresses, host:port each.
type AddressesParams struct {
	Addresses []string `json:"addresses"`
}
