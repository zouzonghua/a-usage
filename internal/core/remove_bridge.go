package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

var errLegacyLayout = errors.New("legacy account layout")
var errCredentialsChanged = errors.New("credentials changed")
var errCurrentAccount = errors.New("current account cannot be removed")

func removeBridgedAccount(s store, a antigravityStore, request bridgeRequest) error {
	id := request.ProfileID
	if id == "system" {
		return errCurrentAccount
	}
	if !profileID.MatchString(id) || len(request.Payload) == 0 {
		return errCredentialsChanged
	}
	var path, index string
	if request.Operation == "agyRemove" {
		path = a.profileTokenPath(id)
		index = filepath.Join(a.root, "antigravity-accounts.json")
		actual, err := readAuth(path)
		if err != nil || !bytes.Equal(actual, request.Payload) {
			return errCredentialsChanged
		}
		target, err := parseAntigravityLogin(actual)
		if err != nil {
			return errCredentialsChanged
		}
		activeData, err := readAuth(a.activeTokenPath())
		if err != nil {
			return err
		}
		if active, err := parseAntigravityLogin(activeData); err == nil && active.matches(target) {
			return errCurrentAccount
		}
	} else {
		path = s.profilePath(id)
		index = filepath.Join(s.root, "accounts.json")
		actual, err := readAuth(path)
		if err != nil || !bytes.Equal(actual, request.Payload) {
			return errCredentialsChanged
		}
		target, err := parseLogin(actual)
		if err != nil {
			return errCredentialsChanged
		}
		activeData, err := readAuth(s.active)
		if err != nil {
			return err
		}
		if active, err := parseLogin(activeData); err == nil && active.matches(target) {
			return errCurrentAccount
		}
		saved, err := s.saved()
		if err != nil {
			return err
		}
		// The legacy Swift action removes every matching profile, rather than
		// just one. Do not silently change this contract for duplicate homes.
		for _, account := range saved {
			if account.id != id && account.matches(target) {
				return errLegacyLayout
			}
		}
	}
	return removeCanonicalProfile(path, index, id, request.Payload)
}

// Move only a canonical, single-credential directory out of the catalog,
// verify the moved snapshot, then reconcile the legacy index. On failure
// restore the directory and index; never recursively delete unrelated files.
func removeCanonicalProfile(path, index, id string, expected []byte) error {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) || !entries[0].Type().IsRegular() {
		return errLegacyLayout
	}
	current, err := readAuth(path)
	if err != nil || !bytes.Equal(current, expected) {
		return errCredentialsChanged
	}
	indexData, err := readAuth(index)
	if err != nil {
		return err
	}
	var updated []byte
	if indexData != nil {
		var records []json.RawMessage
		if json.Unmarshal(indexData, &records) != nil {
			return errLegacyLayout
		}
		keep := make([]json.RawMessage, 0, len(records))
		found := false
		for _, raw := range records {
			var row struct {
				ID   string `json:"id"`
				Home string `json:"homePath"`
			}
			if json.Unmarshal(raw, &row) != nil {
				return errLegacyLayout
			}
			if row.ID == id && filepath.Clean(row.Home) == dir {
				found = true
				continue
			}
			keep = append(keep, raw)
		}
		if found {
			updated, err = json.Marshal(keep)
			if err != nil {
				return err
			}
		}
	}
	backup, err := os.MkdirTemp(filepath.Dir(dir), ".remove-profile-")
	if err != nil {
		return err
	}
	if err = os.Remove(backup); err != nil {
		return err
	}
	if err = os.Rename(dir, backup); err != nil {
		return err
	}
	restore := true
	defer func() {
		if restore {
			_ = os.Rename(backup, dir)
		}
	}()
	moved := filepath.Join(backup, filepath.Base(path))
	actual, err := readAuth(moved)
	if err != nil || !bytes.Equal(actual, expected) {
		return errCredentialsChanged
	}
	entries, err = os.ReadDir(backup)
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		return errLegacyLayout
	}
	if updated != nil {
		if err = writeAuth(index, updated, indexData); err != nil {
			return errCredentialsChanged
		}
	}
	if err = os.Remove(moved); err != nil {
		if updated != nil {
			_ = writeAuth(index, indexData, updated)
		}
		return err
	}
	restore = false
	// Only an empty temporary directory may be removed.
	_ = os.Remove(backup)
	return nil
}
