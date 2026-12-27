package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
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
	a := newAntigravityStore(s)
	provider := "codex"
	if strings.HasPrefix(request.Operation, "agy") {
		provider = "antigravity"
	}
	if !inspectAccountInventory(s, a).compatibleFor(provider) {
		return writeAuthBridgeFailure(out, "legacyIncompatible")
	}
	if request.Operation == "accountRemove" || request.Operation == "agyRemove" {
		err := removeBridgedAccount(s, a, request)
		switch {
		case errors.Is(err, errLegacyLayout):
			return writeAuthBridgeFailure(out, "legacyIncompatible")
		case errors.Is(err, errCurrentAccount):
			return writeAuthBridgeFailure(out, "currentAccountRemoval")
		case errors.Is(err, errCredentialsChanged):
			return writeAuthBridgeFailure(out, "credentialsChanged")
		case err != nil:
			return writeAuthBridgeFailure(out, "accountStorage")
		}
		return json.NewEncoder(out).Encode(bridgeResponse{Result: true})
	}
	if request.Operation == "agyImport" || request.Operation == "agySwitch" {
		return mutateAntigravityAccount(a, request, out)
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
	if request.Operation == "accountReplace" {
		return replaceBridgedAccount(s, request, account, out)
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

// Replace one OAuth profile only when its complete original snapshot still
// matches. The live profile is touched only for the same account identity.
func replaceBridgedAccount(s store, request bridgeRequest, updated login, out io.Writer) error {
	id := request.ProfileID
	if (id != "system" && !profileID.MatchString(id)) || len(request.Payload) == 0 {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	path := s.active
	if id != "system" {
		path = s.profilePath(id)
	}
	currentData, err := readAuth(path)
	if err != nil || !bytes.Equal(currentData, request.Payload) {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	current, err := parseLogin(currentData)
	if err != nil || !current.matches(updated) {
		return writeAuthBridgeFailure(out, "identityMismatch")
	}
	if updated.olderThan(current) {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	systemData, err := readAuth(s.active)
	if err != nil {
		return writeAuthBridgeFailure(out, "accountStorage")
	}
	system, systemErr := parseLogin(systemData)
	isActive := id == "system" || (systemErr == nil && system.matches(current))
	if isActive && !bytes.Equal(systemData, currentData) {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	if id == "system" {
		if _, err := s.archive(updated); err != nil {
			return writeAuthBridgeFailure(out, "accountStorage")
		}
	}
	if err := writeAuth(path, updated.data, currentData); err != nil {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	if isActive && id != "system" {
		if err := writeAuth(s.active, updated.data, systemData); err != nil {
			return writeAuthBridgeFailure(out, "credentialsChanged")
		}
		id = "system"
	}
	return json.NewEncoder(out).Encode(bridgeResponse{Result: codexAccountResult(s, id, updated)})
}

func mutateAntigravityAccount(a antigravityStore, request bridgeRequest, out io.Writer) error {
	if len(request.Payload) == 0 {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	if request.Operation == "agySwitch" {
		if !profileID.MatchString(request.ProfileID) {
			return writeAuthBridgeFailure(out, "credentialsChanged")
		}
		if _, err := a.activateChecked(request.ProfileID, request.Payload); err != nil {
			return writeAuthBridgeFailure(out, "credentialsChanged")
		}
		return json.NewEncoder(out).Encode(bridgeResponse{Result: "system"})
	}
	data, err := readAuth(a.activeTokenPath())
	if err != nil || !bytes.Equal(data, request.Payload) {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	account, err := parseAntigravityLogin(data)
	if err != nil {
		return writeAuthBridgeFailure(out, "invalidAuth")
	}
	id, err := a.archive(account)
	if err != nil {
		return writeAuthBridgeFailure(out, "accountStorage")
	}
	return json.NewEncoder(out).Encode(bridgeResponse{Result: id})
}
