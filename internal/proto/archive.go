package proto

// ArchiveIdleRequest uses a fixed Unix-second cutoff for the entire operation.
type ArchiveIdleRequest struct {
	Before int64 `json:"before"`
}

// ArchiveIdleResult preserves the completed count if a later write fails.
type ArchiveIdleResult struct {
	Archived int    `json:"archived"`
	Error    string `json:"error,omitempty"`
}
