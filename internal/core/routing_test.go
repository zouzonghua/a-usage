package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUUIDRoutingUsesOwnershipNotCredentialValidity(t *testing.T) {
	s := authFixtureStore(t)
	a := newAntigravityStore(s)
	if err := writeAuth(s.profilePath(fixtureID), authFixture("saved", "saved@example.test"), nil); err != nil {
		t.Fatal(err)
	}
	// Codex cannot switch from this current login, but still owns the saved UUID.
	if err := writeAuth(s.active, []byte(`{"OPENAI_API_KEY":"synthetic"}`), nil); err != nil {
		t.Fatal(err)
	}
	p, id, err := resolveAccountTarget(s, a, strings.ToUpper(fixtureID), "codex", false)
	if err != nil || p != "codex" || id != fixtureID {
		t.Fatalf("expected canonical Codex ID, got %q %q %v", p, id, err)
	}
	if err := writeAuth(a.profileTokenPath(fixtureID), []byte(`{"email":"agy@example.test"}`), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveAccountTarget(s, a, fixtureID, "codex", false); err == nil || !strings.Contains(err.Error(), "multiple providers") {
		t.Fatalf("expected ambiguous ownership refusal, got %v", err)
	}
	p, id, err = resolveAccountTarget(s, a, strings.ToUpper(fixtureID), "antigravity", true)
	if err != nil || p != "antigravity" || id != fixtureID {
		t.Fatalf("explicit provider should disambiguate: %q %q %v", p, id, err)
	}
	p, id, err = resolveAccountTarget(s, a, "system", "codex", false)
	if err != nil || p != "codex" || id != "system" {
		t.Fatalf("default system semantics changed: %q %q %v", p, id, err)
	}
}

func TestUUIDRoutingRejectsLinkedOrUnknownProfile(t *testing.T) {
	s := authFixtureStore(t)
	a := newAntigravityStore(s)
	outside := t.TempDir()
	dir := filepath.Dir(a.profileTokenPath(fixtureID))
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	for _, explicit := range []bool{false, true} {
		if _, _, err := resolveAccountTarget(s, a, fixtureID, "antigravity", explicit); err == nil {
			t.Fatal("linked profile accepted")
		}
	}
	if _, _, err := resolveAccountTarget(s, a, fixtureID2, "codex", false); err == nil {
		t.Fatal("unknown UUID accepted")
	}
}

func TestCheckLegacyUUID(t *testing.T) {
	index := filepath.Join(t.TempDir(), "accounts.json")
	if err := checkLegacyUUID(index, fixtureID); err != nil {
		t.Fatal(err)
	}
	records := []byte(`[{"id":"` + fixtureID + `","homePath":"/legacy"}]`)
	if err := writeAuth(index, records, nil); err != nil {
		t.Fatal(err)
	}
	if err := checkLegacyUUID(index, strings.ToUpper(fixtureID)); err == nil {
		t.Fatal("legacy UUID collision ignored")
	}
	if err := checkLegacyUUID(index, fixtureID2); err != nil {
		t.Fatal(err)
	}
	if err := writeAuth(index, []byte("invalid JSON"), records); err != nil {
		t.Fatal(err)
	}
	if err := checkLegacyUUID(index, fixtureID2); err == nil {
		t.Fatal("malformed legacy index ignored")
	}
}
