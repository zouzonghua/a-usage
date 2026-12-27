package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixtureID = "f3cd6acf-4d44-4cfa-ad17-3f162d30ecc7"
const fixtureID2 = "c3cd6acf-4d44-4cfa-ad17-3f162d30ecc7"

func authFixtureStore(t *testing.T) store {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("CODEX_HOME", filepath.Join(dir, "current"))
	t.Setenv("ANTIGRAVITY_HOME", filepath.Join(dir, "agy"))
	s, err := newStore()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStagedAuthBridgeRefreshAndLogin(t *testing.T) {
	s := authFixtureStore(t)
	stage := filepath.Join(s.root, "staging", fixtureID)
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	original := authFixture("original", "fixture@example.test")
	renewed := authFixture("renewed", "fixture@example.test")
	if err := writeAuth(filepath.Join(stage, "auth.json"), original, nil); err != nil {
		t.Fatal(err)
	}
	active := authFixture("active", "separate@example.test")
	if err := writeAuth(s.active, active, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIDGE_FIXTURE", filepath.Join(t.TempDir(), "renewed.json"))
	if err := os.WriteFile(os.Getenv("BRIDGE_FIXTURE"), renewed, 0600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "codex")
	fake := `#!/bin/sh
set -eu
test -z "${OPENAI_API_KEY:-}"
case "$3" in
  app-server)
    IFS= read -r line
    printf '%s\n' '{"id":1,"result":{}}'
    IFS= read -r line
    IFS= read -r line
    cp "$BRIDGE_FIXTURE" "$CODEX_HOME/auth.json"
    printf '%s\n' '{"id":2,"result":{"account":{"type":"chatgpt"}}}'
    ;;
  login)
    cp "$BRIDGE_FIXTURE" "$CODEX_HOME/auth.json"
    ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(exe, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"authRefresh", "authLogin"} {
		req, err := json.Marshal(bridgeRequest{Operation: operation, StagingHome: stage, Executable: exe})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runBridge(bytes.NewReader(req), &out, usageClient); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"result":true`) || strings.Contains(out.String(), "fixture@example.test") {
			t.Fatalf("unexpected result: %s", out.String())
		}
		got, _ := readAuth(filepath.Join(stage, "auth.json"))
		current, _ := readAuth(s.active)
		if !bytes.Equal(got, renewed) || !bytes.Equal(current, active) {
			t.Fatal("staged result or active account changed unexpectedly")
		}
	}
	// Never permit an active or a linked directory to be used as staging.
	for _, path := range []string{filepath.Dir(s.active), filepath.Join(s.root, "staging", fixtureID2)} {
		if path != filepath.Dir(s.active) {
			if err := os.Symlink(stage, path); err != nil {
				t.Fatal(err)
			}
		}
		var out bytes.Buffer
		if err := runAuthBridge(bridgeRequest{Operation: "authRefresh", StagingHome: path, Executable: exe}, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "invalidStaging") {
			t.Fatal("unsafe staging accepted")
		}
	}
}

func TestLegacyMacLayoutInventoryIsReadOnly(t *testing.T) {
	s := authFixtureStore(t)
	a := newAntigravityStore(s)
	home := filepath.Dir(s.profilePath(fixtureID))
	data := authFixture("legacy", "fixture@example.test")
	if err := writeAuth(s.profilePath(fixtureID), data, nil); err != nil {
		t.Fatal(err)
	}
	index, _ := json.Marshal([]map[string]string{{"id": fixtureID, "homePath": home, "email": "fixture@example.test"}})
	indexPath := filepath.Join(s.root, "accounts.json")
	if err := writeAuth(indexPath, index, nil); err != nil {
		t.Fatal(err)
	}
	agy := []byte(`{"email":"agy@example.test","token":"synthetic"}`)
	if err := writeAuth(a.profileTokenPath(fixtureID2), agy, nil); err != nil {
		t.Fatal(err)
	}
	agyIndex, _ := json.Marshal([]map[string]string{{"id": fixtureID2, "homePath": a.profileDir(fixtureID2), "email": "agy@example.test"}})
	if err := writeAuth(filepath.Join(s.root, "antigravity-accounts.json"), agyIndex, nil); err != nil {
		t.Fatal(err)
	}

	inventory := inspectAccountInventory(s, a)
	if !inventory.Compatible || len(inventory.Accounts) != 2 {
		t.Fatalf("unexpected inventory: %+v", inventory)
	}
	got, _ := readAuth(indexPath)
	auth, _ := readAuth(s.profilePath(fixtureID))
	if !bytes.Equal(got, index) || !bytes.Equal(auth, data) {
		t.Fatal("read-only inspection mutated legacy data")
	}
	if err := writeAuth(s.active, []byte(`{"OPENAI_API_KEY":"fixture-key"}`), nil); err != nil {
		t.Fatal(err)
	}
	inventory = inspectAccountInventory(s, a)
	if inventory.Compatible {
		t.Fatal("unsupported API-key profile must block migration")
	}
	encoded, _ := json.Marshal(inventory)
	if strings.Contains(string(encoded), "fixture-key") || strings.Contains(string(encoded), "synthetic") {
		t.Fatal("credential leaked")
	}
}

func TestAccountBridgeArchivesAndSwitchesLegacyProfiles(t *testing.T) {
	s := authFixtureStore(t)
	active := authFixture("active", "active@example.test")
	if err := writeAuth(s.active, active, nil); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(s.root, "staging", fixtureID)
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	other := authFixture("other", "other@example.test")
	if err := writeAuth(filepath.Join(stage, "auth.json"), other, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runAccountBridge(bridgeRequest{Operation: "accountImport", StagingHome: stage, Payload: active}, &out); err != nil {
		t.Fatal(err)
	}
	var response struct{ Result bridgedCodexAccount }
	if err := json.Unmarshal(out.Bytes(), &response); err != nil || !profileID.MatchString(response.Result.ID) {
		t.Fatalf("invalid import result: %s", out.String())
	}
	id := response.Result.ID
	current, _ := readAuth(s.active)
	saved, _ := readAuth(s.profilePath(id))
	if !bytes.Equal(current, active) || !bytes.Equal(saved, other) {
		t.Fatal("import changed the active account or lost saved credential")
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "accountSwitch", ProfileID: id, Payload: active}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "credentialsChanged") {
		t.Fatal("stale target accepted")
	}
	current, _ = readAuth(s.active)
	if !bytes.Equal(current, active) {
		t.Fatal("stale switch changed active credential")
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "accountSwitch", ProfileID: id, Payload: other}, &out); err != nil {
		t.Fatal(err)
	}
	current, _ = readAuth(s.active)
	if !bytes.Equal(current, other) {
		t.Fatalf("switch did not activate target: %s", out.String())
	}
	accounts, err := s.saved()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range accounts {
		if bytes.Equal(a.data, active) {
			found = true
		}
	}
	if !found {
		t.Fatal("original active login not archived")
	}
	// Existing Swift indexes are never removed by the compatibility adapter.
	index := filepath.Join(s.root, "accounts.json")
	legacy := []byte(`[{"id":"missing","homePath":"/not-a-managed-profile"}]`)
	if err := writeAuth(index, legacy, nil); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "accountSwitch", ProfileID: id, Payload: other}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "legacyIncompatible") {
		t.Fatal("incompatible legacy layout mutated")
	}
	got, _ := readAuth(index)
	if !bytes.Equal(got, legacy) {
		t.Fatal("legacy metadata changed")
	}
}

func TestSharedReplaceAndRemoveSafely(t *testing.T) {
	s := authFixtureStore(t)
	active := authFixture("original", "active@example.test")
	if err := writeAuth(s.active, active, nil); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(s.root, "staging", fixtureID)
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	other := authFixture("other", "other@example.test")
	if err := writeAuth(filepath.Join(stage, "auth.json"), other, nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runAccountBridge(bridgeRequest{Operation: "accountReplace", ProfileID: "system", StagingHome: stage, Payload: active}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "identityMismatch") {
		t.Fatal("cross-account replacement accepted")
	}
	current, _ := readAuth(s.active)
	if !bytes.Equal(current, active) {
		t.Fatal("current account altered")
	}
	updated := authFixture("updated", "active@example.test")
	if err := writeAuth(filepath.Join(stage, "auth.json"), updated, other); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "accountReplace", ProfileID: "system", StagingHome: stage, Payload: active}, &out); err != nil {
		t.Fatal(err)
	}
	current, _ = readAuth(s.active)
	if !bytes.Equal(current, updated) {
		t.Fatalf("replacement failed: %s", out.String())
	}
	account, err := parseLogin(other)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.archive(account)
	if err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(s.root, "accounts.json")
	index, _ := json.Marshal([]map[string]string{{"id": id, "homePath": filepath.Dir(s.profilePath(id)), "note": "keep-unrelated-fields"}})
	if err := writeAuth(indexPath, index, nil); err != nil {
		t.Fatal(err)
	}
	// Extra user files require legacy handling, and cannot be deleted by Go.
	extra := filepath.Join(filepath.Dir(s.profilePath(id)), "config.toml")
	if err := os.WriteFile(extra, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "accountRemove", ProfileID: id, Payload: other}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "legacyIncompatible") {
		t.Fatal("unexpected directory was removed")
	}
	if data, err := os.ReadFile(extra); err != nil || string(data) != "preserve" {
		t.Fatal("extra file lost")
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "accountRemove", ProfileID: id, Payload: active}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "credentialsChanged") {
		t.Fatal("stale deletion accepted")
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "accountRemove", ProfileID: id, Payload: other}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"result":true`) {
		t.Fatalf("remove failed: %s", out.String())
	}
	if _, err := os.Stat(filepath.Dir(s.profilePath(id))); !os.IsNotExist(err) {
		t.Fatal("removed profile still exists")
	}
	got, _ := readAuth(indexPath)
	if string(got) != "[]" {
		t.Fatal("legacy index not reconciled")
	}
	current, _ = readAuth(s.active)
	if !bytes.Equal(current, updated) {
		t.Fatal("active credentials lost")
	}
}

func TestSharedAntigravityAccountOperations(t *testing.T) {
	s := authFixtureStore(t)
	a := newAntigravityStore(s)
	active := []byte(`{"email":"current@example.test","token":"fixture1"}`)
	other := []byte(`{"email":"other@example.test","token":"fixture2"}`)
	if err := writeAuth(a.activeTokenPath(), active, nil); err != nil {
		t.Fatal(err)
	}
	login, err := parseAntigravityLogin(other)
	if err != nil {
		t.Fatal(err)
	}
	id, err := a.archive(login)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runAccountBridge(bridgeRequest{Operation: "agyImport", Payload: active}, &out); err != nil {
		t.Fatal(err)
	}
	var result struct{ Result string }
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || !profileID.MatchString(result.Result) {
		t.Fatalf("agy import error: %s", out.String())
	}
	originalID := result.Result
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "agySwitch", ProfileID: id, Payload: other}, &out); err != nil {
		t.Fatal(err)
	}
	current, _ := readAuth(a.activeTokenPath())
	if !bytes.Equal(current, other) {
		t.Fatalf("agy switch failed: %s", out.String())
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "agyRemove", ProfileID: id, Payload: other}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "currentAccountRemoval") {
		t.Fatal("active AGY account removed")
	}
	out.Reset()
	if err := runAccountBridge(bridgeRequest{Operation: "agyRemove", ProfileID: originalID, Payload: active}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"result":true`) {
		t.Fatalf("agy removal failed: %s", out.String())
	}
	current, _ = readAuth(a.activeTokenPath())
	if !bytes.Equal(current, other) {
		t.Fatal("agy current lost")
	}
}

func TestSharedAGYStatusUsesIsolatedProfile(t *testing.T) {
	s := authFixtureStore(t)
	a := newAntigravityStore(s)
	active := []byte(`{"email":"active@example.test","token":"current"}`)
	saved := []byte(`{"email":"saved@example.test","token":"original"}`)
	if err := writeAuth(a.activeTokenPath(), active, nil); err != nil {
		t.Fatal(err)
	}
	if err := writeAuth(a.profileTokenPath(fixtureID), saved, nil); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "agy")
	fake := `#!/bin/sh
set -eu
test "$*" = "usage --json"
token="$HOME/.gemini/antigravity-cli/antigravity-oauth-token-unified"
grep -q 'saved@example.test' "$token"
printf '%s' '{"email":"saved@example.test","token":"renewed"}' > "$token"
printf '%s\n' '{"status":"SUCCESS","command":{"data":{"groups":[{"buckets":[{"window":"weekly","remaining_fraction":0.5}]}]}}}'
`
	if err := os.WriteFile(exe, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runAGYBridge(bridgeRequest{ProfileID: fixtureID, Executable: exe, Payload: saved}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"remainingPercent":50`) {
		t.Fatalf("unexpected AGY result: %s", out.String())
	}
	current, _ := readAuth(a.activeTokenPath())
	actual, _ := readAuth(a.profileTokenPath(fixtureID))
	if !bytes.Equal(current, active) || !strings.Contains(string(actual), "renewed") || strings.Contains(out.String(), "renewed") {
		t.Fatal("AGY isolation or output confidentiality failed")
	}
	// A separate unsupported Codex profile must not block AGY.
	if err := writeAuth(s.active, []byte(`{"OPENAI_API_KEY":"fixture"}`), nil); err != nil {
		t.Fatal(err)
	}
	inventory := inspectAccountInventory(s, a)
	if inventory.compatibleFor("codex") || !inventory.compatibleFor("antigravity") {
		t.Fatal("provider-specific compatibility failed")
	}
}
