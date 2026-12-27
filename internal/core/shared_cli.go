package core

import (
	"errors"
	"fmt"
)

// Called with the credential store lock held. Never silently omit profiles
// that the Swift app can read but the canonical Go store cannot.
func verifySharedLayout(s store, provider string) error {
	inventory := inspectAccountInventory(s, newAntigravityStore(s))
	if provider == "" {
		if inventory.Compatible {
			return nil
		}
		return errors.New("some accounts require the macOS app; use the app or select a compatible provider with -p")
	}
	if !inventory.compatibleFor(provider) {
		return fmt.Errorf("%s accounts require the macOS app (legacy or unsupported credentials)", provider)
	}
	return nil
}

// Preserve the Swift account index and non-credential files. Both entry
// points call the same validated removal function under the store lock.
func removeSharedCLIAccount(s store, provider, id string) error {
	if id == "system" {
		return errCurrentAccount
	}
	if !profileID.MatchString(id) {
		return errors.New("unknown account ID; run accounts to list IDs")
	}
	a := newAntigravityStore(s)
	operation, path := "accountRemove", s.profilePath(id)
	if provider == "antigravity" {
		operation, path = "agyRemove", a.profileTokenPath(id)
	}
	data, err := readAuth(path)
	if err != nil {
		return err
	}
	if data == nil {
		return errors.New("unknown account ID; run accounts to list IDs")
	}
	err = removeBridgedAccount(s, a, bridgeRequest{Operation: operation, ProfileID: id, Payload: data})
	if errors.Is(err, errLegacyLayout) {
		return errors.New("this account requires the macOS app for removal")
	}
	if err == nil {
		fmt.Printf("Removed %s\n", id)
	}
	return err
}
