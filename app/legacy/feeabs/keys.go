package feeabs

const (
	// ModuleName is the name the fee abstraction module ran under.
	ModuleName = "feeabs"

	// RouterKey is the gov route the proposal contents name. No route is
	// registered for it, so those proposals cannot execute.
	RouterKey = ModuleName

	// IBCPortID is the port the module bound, kept for DefaultGenesis.
	IBCPortID = "feeabs"
)
