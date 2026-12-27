package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedCLIRejectsUnsupportedProviderOnly(t *testing.T) {
	s := authFixtureStore(t)
	a := newAntigravityStore(s)
	if err := writeAuth(s.active, []byte(`{"OPENAI_API_KEY":"synthetic"}`), nil); err != nil {
		t.Fatal(err)
	}
	if err := writeAuth(a.activeTokenPath(), []byte(`{"email":"agy@example.test"}`), nil); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"", "codex"} {
		if err := verifySharedLayout(s, provider); err == nil || !strings.Contains(err.Error(), "macOS app") {
			t.Fatalf("%q unexpectedly accepted: %v", provider, err)
		}
	}
	if err := verifySharedLayout(s, "antigravity"); err != nil {
		t.Fatal(err)
	}
}

func TestSharedCLIRemovalPreservesSwiftIndex(t *testing.T) {
	s := authFixtureStore(t)
	a := newAntigravityStore(s)
	for _, tc := range []struct {
		provider, path, index string
		credential            []byte
	}{
		{"codex", s.profilePath(fixtureID), filepath.Join(s.root, "accounts.json"), authFixture("saved", "saved@example.test")},
		{"antigravity", a.profileTokenPath(fixtureID), filepath.Join(s.root, "antigravity-accounts.json"), []byte(`{"email":"saved@example.test"}`)},
	} {
		if err := writeAuth(tc.path, tc.credential, nil); err != nil {
			t.Fatal(err)
		}
		records, _ := json.Marshal([]map[string]string{{"id": fixtureID, "homePath": filepath.Dir(tc.path)}})
		if err := writeAuth(tc.index, records, nil); err != nil {
			t.Fatal(err)
		}
		if err := verifySharedLayout(s, tc.provider); err != nil {
			t.Fatal(err)
		}
		extra := filepath.Join(filepath.Dir(tc.path), "keep")
		if err := os.WriteFile(extra, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := removeSharedCLIAccount(s, tc.provider, fixtureID); err == nil {
			t.Fatal("removal unexpectedly accepted profile with extra files")
		}
		if got, _ := readAuth(tc.index); !bytes.Equal(got, records) {
			t.Fatal("refused removal modified index")
		}
		if got, _ := readAuth(tc.path); !bytes.Equal(got, tc.credential) {
			t.Fatal("refused removal modified credential")
		}
		if err := os.Remove(extra); err != nil {
			t.Fatal(err)
		}
		if err := removeSharedCLIAccount(s, tc.provider, fixtureID); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(tc.path); !os.IsNotExist(err) {
			t.Fatal("credential still exists")
		}
		if got, _ := readAuth(tc.index); string(got) != "[]" {
			t.Fatalf("expected reconciled index, got %s", got)
		}
		if err := verifySharedLayout(s, tc.provider); err != nil {
			t.Fatal(err)
		}
	}
}
