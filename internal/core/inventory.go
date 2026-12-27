package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type accountRecord struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Source   string `json:"source"`
	Kind     string `json:"kind"`
	Email    string `json:"email,omitempty"`
	Home     string `json:"homePath"`
}

type accountInventory struct {
	Compatible bool            `json:"compatible"`
	Accounts   []accountRecord `json:"accounts"`
	Warnings   []string        `json:"warnings"`
}

func (i accountInventory) compatibleFor(provider string) bool {
	for _, warning := range i.Warnings {
		if strings.HasPrefix(warning, provider+" ") || strings.HasPrefix(warning, provider+":") {
			return false
		}
	}
	return true
}

// Read the actual layout, including records the Linux OAuth store cannot
// currently manage. Do not create directories, synchronize, or modify auth.
func inspectAccountInventory(s store, a antigravityStore) accountInventory {
	result := accountInventory{Compatible: true, Accounts: []accountRecord{}, Warnings: []string{}}
	warn := func(message string) {
		result.Compatible = false
		result.Warnings = append(result.Warnings, message)
	}
	inspect := func(provider, source, id, home, credential string) {
		record := accountRecord{ID: id, Provider: provider, Source: source, Home: home, Kind: "invalid"}
		data, err := readAuth(credential)
		if err == nil && data == nil && source == "system" {
			return
		}
		if err == nil && data != nil {
			switch provider {
			case "codex":
				if account, err := parseLogin(data); err == nil {
					record.Kind, record.Email = "oauth", account.email
					if account.workspace == "" || (account.user == "" && account.email == "") {
						record.Kind = "unidentified"
					}
				} else {
					var auth struct {
						Key string `json:"OPENAI_API_KEY"`
					}
					if json.Unmarshal(data, &auth) == nil && auth.Key != "" {
						record.Kind = "apiKey"
					}
				}
			case "antigravity":
				if account, err := parseAntigravityLogin(data); err == nil {
					record.Kind, record.Email = "oauth", account.email
					if source == "saved" && filepath.Base(credential) != agyTokenFileName {
						record.Kind = "legacyToken"
					}
				}
			}
		}
		if record.Kind != "oauth" {
			warn(provider + " " + source + " " + id + ": " + record.Kind)
		}
		result.Accounts = append(result.Accounts, record)
	}
	inspect("codex", "system", "system", filepath.Dir(s.active), s.active)
	inspect("antigravity", "system", "system", a.activeHome, a.activeTokenPath())
	for _, spec := range []struct{ provider, dir, index string }{
		{"codex", filepath.Join(s.root, "accounts"), filepath.Join(s.root, "accounts.json")},
		{"antigravity", filepath.Join(s.root, "antigravity-accounts"), filepath.Join(s.root, "antigravity-accounts.json")},
	} {
		entries, err := os.ReadDir(spec.dir)
		if err != nil && !os.IsNotExist(err) {
			warn(spec.provider + ": account directory unavailable")
			continue
		}
		known := map[string]bool{}
		for _, entry := range entries {
			if !entry.IsDir() {
				if entry.Type()&os.ModeSymlink != 0 {
					warn(spec.provider + ": unexpected linked profile")
				}
				continue
			}
			id := entry.Name()
			if !profileID.MatchString(id) {
				warn(spec.provider + ": non-standard profile directory")
				continue
			}
			home := filepath.Join(spec.dir, id)
			known[id] = true
			file := filepath.Join(home, "auth.json")
			if spec.provider == "antigravity" {
				file = filepath.Join(home, resolveAgyTokenFileName(home))
			}
			inspect(spec.provider, "saved", id, home, file)
		}
		// Existing Swift releases also keep a metadata index. Validate it
		// against the directories instead of trusting arbitrary saved paths.
		data, err := readAuth(spec.index)
		if err != nil {
			warn(spec.provider + ": legacy account index unreadable")
			continue
		}
		if data == nil {
			continue
		}
		var index []struct {
			ID   string `json:"id"`
			Home string `json:"homePath"`
		}
		if json.Unmarshal(data, &index) != nil {
			warn(spec.provider + ": invalid legacy account index")
			continue
		}
		for _, record := range index {
			if !known[record.ID] || filepath.Clean(record.Home) != filepath.Join(spec.dir, record.ID) {
				warn(spec.provider + ": legacy index requires reconciliation")
			}
		}
	}
	return result
}
