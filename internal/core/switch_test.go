package core

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
)

func TestCodexSafeSwitch(t *testing.T) {
	for _, scenario := range []string{"refresh", "failure", "outgoing-change", "target-change", "same-account", "system", "no-current"} {
		t.Run(scenario, func(t *testing.T) {
			s := authFixtureStore(t)
			alpha := authFixture("alpha", "alpha@example.test")
			refreshed := authFixture("refreshed", "alpha@example.test")
			beta := authFixture("beta", "beta@example.test")
			if scenario == "same-account" {
				beta = refreshed
			}
			if scenario != "no-current" {
				if err := writeAuth(s.active, alpha, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeAuth(s.profilePath(fixtureID), beta, nil); err != nil {
				t.Fatal(err)
			}
			calls := 0
			expected := alpha
			id := fixtureID
			if scenario == "system" {
				id = "system"
			}
			_, changed, err := s.switchCodexSafely(id, func(home string) error {
				calls++
				if home != filepath.Dir(s.active) {
					t.Fatal("wrong home")
				}
				switch scenario {
				case "refresh":
					return writeAuth(s.active, refreshed, alpha)
				case "failure":
					return errors.New("daemon still open")
				case "outgoing-change":
					expected = authFixture("third", "third@example.test")
					return writeAuth(s.active, expected, alpha)
				case "target-change":
					return writeAuth(s.profilePath(fixtureID), alpha, beta)
				case "no-current":
					return nil
				default:
					t.Fatal("unexpected stop")
					return nil
				}
			})
			switch scenario {
			case "refresh", "no-current":
				expected = beta
				if err != nil || !changed || calls != 1 {
					t.Fatalf("switch failed: changed=%v calls=%d err=%v", changed, calls, err)
				}
			case "same-account", "system":
				if err != nil || changed || calls != 0 {
					t.Fatalf("no-op attempted stop: changed=%v calls=%d err=%v", changed, calls, err)
				}
			default:
				if err == nil || changed || calls != 1 {
					t.Fatalf("unsafe switch: changed=%v calls=%d err=%v", changed, calls, err)
				}
			}
			current, err := readAuth(s.active)
			if err != nil || !bytes.Equal(current, expected) {
				t.Fatal("wrong active credential")
			}
			if scenario == "refresh" {
				saved, err := s.saved()
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, item := range saved {
					if item.email == "alpha@example.test" {
						found = bytes.Equal(item.data, refreshed)
					}
				}
				if !found {
					t.Fatal("last daemon refresh not archived")
				}
			}
		})
	}
}
