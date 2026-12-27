package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Resolve profile ownership before validating the credentials for the requested
// operation. A malformed login still owns its UUID, and must not cause an
// implicit switch/remove to fall through to another provider.
func resolveAccountTarget(s store, a antigravityStore, id, provider string, explicit bool) (string, string, error) {
	if id == "system" {
		return provider, id, nil
	}
	if !profileID.MatchString(id) {
		return "", "", fmt.Errorf("unknown account ID; run accounts to list IDs")
	}
	var resolvedProvider, resolvedID string
	for _, candidate := range []struct{ provider, directory, index string }{
		{"codex", filepath.Join(s.root, "accounts"), filepath.Join(s.root, "accounts.json")},
		{"antigravity", filepath.Join(a.root, "antigravity-accounts"), filepath.Join(a.root, "antigravity-accounts.json")},
	} {
		if explicit && candidate.provider != provider {
			continue
		}
		actual, err := findProfileUUID(candidate.directory, id)
		if err != nil {
			return "", "", fmt.Errorf("%s: %w", candidate.provider, err)
		}
		if actual == "" {
			// Older macOS profiles can be indexed by a noncanonical ID/path.
			// Do not silently choose another provider if this index claims the
			// requested UUID or cannot be inspected.
			if !explicit && runtime.GOOS == "darwin" {
				if err := checkLegacyUUID(candidate.index, id); err != nil {
					return "", "", fmt.Errorf("%s: %w; use the macOS app or select a provider with -p", candidate.provider, err)
				}
			}
			continue
		}
		if resolvedProvider != "" {
			return "", "", fmt.Errorf("account ID matches multiple providers; pass -p codex or -p antigravity")
		}
		resolvedProvider, resolvedID = candidate.provider, actual
	}
	if resolvedProvider == "" {
		return "", "", fmt.Errorf("unknown account ID; run accounts to list IDs")
	}
	return resolvedProvider, resolvedID, nil
}

func findProfileUUID(directory, requested string) (string, error) {
	entries, err := os.ReadDir(directory)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var found string
	for _, entry := range entries {
		if !strings.EqualFold(entry.Name(), requested) {
			continue
		}
		if found != "" {
			return "", fmt.Errorf("account UUID is ambiguous within the provider")
		}
		if !entry.IsDir() {
			return "", fmt.Errorf("account UUID does not identify a real profile directory")
		}
		found = entry.Name()
	}
	return found, nil
}

func checkLegacyUUID(index, requested string) error {
	data, err := readAuth(index)
	if err != nil || data == nil {
		return err
	}
	var entries []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("cannot inspect legacy account index")
	}
	for _, entry := range entries {
		if strings.EqualFold(entry.ID, requested) {
			return fmt.Errorf("account UUID appears in a legacy account index")
		}
	}
	return nil
}
