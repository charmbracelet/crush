package proto

// SupervisorIdentity identifies a Rust execution supervisor serving
// /v1/version. It is additive: old clients ignore the unknown field,
// and clients that understand it accept protocol 1 as compatible
// regardless of version/build differences.
type SupervisorIdentity struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	BuildID  string `json:"build_id"`
	Protocol int    `json:"protocol"`
}

// SupervisorProtocolV1 is the wire protocol version this client accepts
// as a compatible Rust supervisor.
const SupervisorProtocolV1 = 1

// VersionInfo represents version information about the server.
type VersionInfo struct {
	Version    string              `json:"version"`
	Commit     string              `json:"commit"`
	BuildID    string              `json:"build_id"`
	GoVersion  string              `json:"go_version"`
	Platform   string              `json:"platform"`
	Supervisor *SupervisorIdentity `json:"supervisor,omitempty"`
}
