package proto

// ProtocolVersion is bumped only for changes that break existing clients.
const ProtocolVersion = 1

// VersionInfo represents version information about the server.
type VersionInfo struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildID   string `json:"build_id"`
	GoVersion string `json:"go_version"`
	Platform  string `json:"platform"`
	// ProtocolVersion is the server's [ProtocolVersion]; older servers omit it.
	ProtocolVersion int `json:"protocol_version,omitempty"`
	// HostID is the server's [hostid.Get], from which a client tells whether
	// they share a machine and user. It is empty if the server cannot say.
	HostID string `json:"host_id,omitempty"`
}
