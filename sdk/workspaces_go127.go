//go:build go1.27

package sdk

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"io"
)

// decodeWorkspaces decodes the server's list of workspaces. Each entry
// carries its workspace's whole config, often hundreds of KB, and clients
// may poll the list, so it is decoded as it streams in, skipping what
// WorkspaceInfo does not keep instead of holding it.
func decodeWorkspaces(r io.Reader) ([]WorkspaceInfo, error) {
	var list []WorkspaceInfo
	if err := jsonv2.UnmarshalDecode(jsontext.NewDecoder(r), &list); err != nil {
		return nil, err
	}
	return list, nil
}
