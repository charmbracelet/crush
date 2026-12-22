//go:build !go1.27

package sdk

import (
	"encoding/json"
	"io"
)

// decodeWorkspaces decodes the server's list of workspaces one entry at a
// time, as each carries its workspace's whole config. Go 1.27 and later
// stream it further, without holding any entry whole.
func decodeWorkspaces(r io.Reader) ([]WorkspaceInfo, error) {
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok == nil {
		return nil, err // A null list is an empty one.
	}
	var list []WorkspaceInfo
	for dec.More() {
		var info WorkspaceInfo
		if err := dec.Decode(&info); err != nil {
			return nil, err
		}
		list = append(list, info)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return list, nil
}
