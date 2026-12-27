package core

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"time"
)

type bridgedCodexAccount struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	AccountID string `json:"accountID,omitempty"`
	UserID    string `json:"userID,omitempty"`
	Home      string `json:"homePath"`
	Source    string `json:"source"`
}

func codexAccountResult(s store, id string, account login) bridgedCodexAccount {
	home, source := filepath.Dir(s.profilePath(id)), "saved"
	if id == "system" {
		home, source = filepath.Dir(s.active), "system"
	}
	return bridgedCodexAccount{id, account.label(id), account.workspace, account.user, home, source}
}

// Explicit user-driven imports and switches use the existing shared store.
// The old macOS index is left intact; old versions also discover UUID homes.
// On an incompatible legacy layout return before writing any credentials.
func runAccountBridge(request bridgeRequest, out io.Writer) error {
	s, err := newStore()
	if err != nil {
		return writeAuthBridgeFailure(out, "accountStorage")
	}
	lock, err := s.lock()
	if err != nil {
		return writeAuthBridgeFailure(out, "accountStorage")
	}
	defer lock.Close()
	if !inspectAccountInventory(s, newAntigravityStore(s)).Compatible {
		return writeAuthBridgeFailure(out, "legacyIncompatible")
	}
	if request.Operation == "accountSwitch" {
		if !profileID.MatchString(request.ProfileID) || len(request.Payload) == 0 {
			return writeAuthBridgeFailure(out, "credentialsChanged")
		}
		account, err := s.activateChecked(request.ProfileID, request.Payload)
		if err != nil {
			return writeAuthBridgeFailure(out, "credentialsChanged")
		}
		return json.NewEncoder(out).Encode(bridgeResponse{Result: codexAccountResult(s, "system", account)})
	}
	home, err := stagedAuthHome(request.StagingHome)
	if err != nil {
		return writeAuthBridgeFailure(out, "invalidStaging")
	}
	data, err := readAuth(filepath.Join(home, "auth.json"))
	if err != nil {
		return writeAuthBridgeFailure(out, "invalidAuth")
	}
	account, err := parseLogin(data)
	if err != nil || (!account.expiry.IsZero() && !account.expiry.After(time.Now())) {
		return writeAuthBridgeFailure(out, "invalidAuth")
	}
	currentData, err := readAuth(s.active)
	if err != nil {
		return writeAuthBridgeFailure(out, "accountStorage")
	}
	current, currentErr := parseLogin(currentData)
	matches := currentErr == nil && current.matches(account)
	if matches && (!bytes.Equal(currentData, request.Payload) || account.olderThan(current)) {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	id, err := s.archive(account)
	if err != nil {
		return writeAuthBridgeFailure(out, "accountStorage")
	}
	// archive may preserve a more recent saved token; use the saved snapshot.
	saved, err := s.savedByID(id)
	if err != nil {
		return writeAuthBridgeFailure(out, "accountStorage")
	}
	if matches {
		if saved.olderThan(current) {
			return writeAuthBridgeFailure(out, "credentialsChanged")
		}
		if err := writeAuth(s.active, saved.data, currentData); err != nil {
			return writeAuthBridgeFailure(out, "credentialsChanged")
		}
		id = "system"
	}
	return json.NewEncoder(out).Encode(bridgeResponse{Result: codexAccountResult(s, id, saved)})
}
