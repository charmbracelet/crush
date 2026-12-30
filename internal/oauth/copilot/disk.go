package copilot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// HasRefreshTokenOnDisk checks for a saved GitHub token without exchanging it.
func HasRefreshTokenOnDisk() bool {
	_, ok := RefreshTokenFromDisk()
	return ok
}

func RefreshTokenFromDisk() (string, bool) {
	path := tokenFilePath()
	// An unset home directory must not turn this into a project-relative
	// credential lookup.
	if !filepath.IsAbs(path) {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var content map[string]struct {
		User        string `json:"user"`
		OAuthToken  string `json:"oauth_token"`
		GitHubAppID string `json:"githubAppId"`
	}
	if err := json.Unmarshal(data, &content); err != nil {
		return "", false
	}
	token := strings.TrimSpace(content["github.com:Iv1.b507a08c87ecfe98"].OAuthToken)
	return token, token != ""
}

func tokenFilePath() string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(os.Getenv("LOCALAPPDATA"), "github-copilot/apps.json")
	default:
		return filepath.Join(os.Getenv("HOME"), ".config/github-copilot/apps.json")
	}
}
