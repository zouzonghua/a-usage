package core

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func statusFixture(t *testing.T, count int) store {
	t.Helper()
	dir := t.TempDir()
	s := store{active: filepath.Join(dir, "current", "auth.json"), root: filepath.Join(dir, "store")}
	if err := writeAuth(s.active, authFixture("0", "account0@example.test"), nil); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < count; i++ {
		login, err := parseLogin(authFixture(fmt.Sprint(i), fmt.Sprintf("account%d@example.test", i)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.archive(login); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func statusResponse(req *http.Request) (*http.Response, error) {
	var body string
	switch req.URL.Path {
	case "/backend-api/wham/usage":
		body = `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":25}}}`
	case "/backend-api/wham/rate-limit-reset-credits":
		body = `{"available_count":2}`
	case "/backend-api/subscriptions":
		body = `{"active_until":"2027-01-15T08:00:00Z"}`
	default:
		return nil, fmt.Errorf("unexpected endpoint: %s", req.URL.Path)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestStatusBoundedConcurrencyAndOrder(t *testing.T) {
	s := statusFixture(t, 6)
	accounts, err := s.listedAccounts()
	if err != nil {
		t.Fatal(err)
	}

	var inFlight, peak, calls atomic.Int32
	// A barrier ensures four first-wave requests really overlap, without
	// asserting a wall-clock threshold that would be flaky on CI runners.
	barrier := make(chan struct{})
	var reached sync.Once
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		calls.Add(1)
		if n == statusConcurrency {
			reached.Do(func() { close(barrier) })
		}
		select {
		case <-barrier:
		case <-time.After(3 * time.Second):
			return nil, fmt.Errorf("status requests did not overlap")
		}
		time.Sleep(10 * time.Millisecond)
		return statusResponse(req)
	})}
	var output strings.Builder
	if err := printAllStatuses(&output, s, client); err != nil {
		t.Fatal(err)
	}
	if peak.Load() != statusConcurrency || calls.Load() != 18 {
		t.Fatalf("peak=%d calls=%d, want %d and 18", peak.Load(), calls.Load(), statusConcurrency)
	}
	last := -1
	for _, account := range accounts {
		index := strings.Index(output.String(), account.label(account.id))
		if index <= last {
			t.Fatalf("account output not in original order: %s", output.String())
		}
		last = index
	}
}

func TestStatusDetailsOverlapAndOptionalFailure(t *testing.T) {
	s := statusFixture(t, 1)
	started := make(chan struct{}, 2)
	both := make(chan struct{})
	var once sync.Once
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != usageURL {
			started <- struct{}{}
			if len(started) == 2 {
				once.Do(func() { close(both) })
			}
			select {
			case <-both:
			case <-time.After(3 * time.Second):
				return nil, fmt.Errorf("detail requests did not overlap")
			}
			if req.URL.Path == "/backend-api/wham/rate-limit-reset-credits" {
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}
		}
		return statusResponse(req)
	})}
	var output strings.Builder
	if err := printAllStatuses(&output, s, client); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Reset credits: unavailable") ||
		strings.Contains(output.String(), "Subscription expires: unavailable") ||
		!strings.Contains(output.String(), "75% remaining") {
		t.Fatalf("optional failure affected other data: %s", output.String())
	}
}

func TestStatusProvidersOverlapAndRemainOrdered(t *testing.T) {
	s := statusFixture(t, 1)
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ANTIGRAVITY_HOME", filepath.Join(dir, "agy-system"))
	if err := writeAuth(filepath.Join(dir, "agy-system", agyTokenFileName), []byte(`{"email":"agy@example.test","token":"fixture"}`), nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STATUS_TEST_DIR", dir)
	exe := filepath.Join(dir, "agy")
	fake := `#!/bin/sh
set -eu
test "$*" = "usage --json"
touch "$STATUS_TEST_DIR/agy-started"
i=0
while [ ! -f "$STATUS_TEST_DIR/codex-started" ]; do
  i=$((i+1))
  test "$i" -lt 100
  sleep 0.03
done
printf '%s\n' '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Models","buckets":[{"window":"weekly","remaining_fraction":0.5}]}]}}}'
`
	if err := os.WriteFile(exe, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CLI_PATH", exe)
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == usageURL {
			if err := os.WriteFile(filepath.Join(dir, "codex-started"), nil, 0600); err != nil {
				return nil, err
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				if _, err := os.Stat(filepath.Join(dir, "agy-started")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					return nil, fmt.Errorf("Antigravity did not start concurrently")
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		return statusResponse(req)
	})}
	var output strings.Builder
	if err := printAllProviderStatuses(&output, s, client); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	if !strings.HasPrefix(text, "Codex\n") || !strings.Contains(text, "\nAntigravity\n") ||
		!strings.Contains(text, "agy@example.test") || !strings.Contains(text, "50% remaining") {
		t.Fatalf("unexpected provider output: %s", text)
	}
}

func TestStatusUsesRenewedCredentialsForDetails(t *testing.T) {
	s := statusFixture(t, 1)
	dir := t.TempDir()
	renewed := authFixture("renewed", "account0@example.test")
	renewedPath := filepath.Join(dir, "renewed.json")
	if err := os.WriteFile(renewedPath, renewed, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("RENEWED_STATUS_FIXTURE", renewedPath)
	fake := `#!/bin/sh
set -eu
IFS= read -r request
printf '%s\n' '{"id":1,"result":{}}'
IFS= read -r request
IFS= read -r request
cp "$RENEWED_STATUS_FIXTURE" "$CODEX_HOME/auth.json"
printf '%s\n' '{"id":2,"result":{"account":{"type":"chatgpt"}}}'
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	var details atomic.Int32
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		token := req.Header.Get("Authorization")
		if req.URL.String() == usageURL && strings.HasSuffix(token, ".0") {
			return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
		if !strings.HasSuffix(token, ".renewed") {
			return nil, fmt.Errorf("stale credential")
		}
		if req.URL.String() != usageURL {
			details.Add(1)
		}
		return statusResponse(req)
	})}
	var output strings.Builder
	if err := printAllStatuses(&output, s, client); err != nil {
		t.Fatal(err)
	}
	data, err := readAuth(s.active)
	if err != nil || string(data) != string(renewed) || details.Load() != 2 ||
		!strings.Contains(output.String(), "Reset credits: 2") ||
		strings.Contains(output.String(), "Subscription expires: unavailable") {
		t.Fatalf("renewal/details not preserved: %s, %v", output.String(), err)
	}
}

func TestStatusAntigravitySavedHomesAreIsolated(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	a := antigravityStore{root: filepath.Join(dir, "store"), activeHome: filepath.Join(dir, "system")}
	t.Setenv("ANTIGRAVITY_HOME", a.activeHome)
	t.Setenv("STATUS_TEST_DIR", dir)
	if err := writeAuth(a.activeTokenPath(), []byte(`{"email":"active@example.test","token":"old"}`), nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alpha", "beta"} {
		login, err := parseAntigravityLogin([]byte(fmt.Sprintf(`{"email":"%s@example.test","token":"old"}`, name)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.archive(login); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(dir, "agy")
	fake := `#!/bin/sh
set -eu
test "$*" = "usage --json"
if [ -n "${ANTIGRAVITY_HOME:-}" ]; then
  # The active process may refresh a companion session file.
  printf '%s' 'active-session-ready' > "$ANTIGRAVITY_HOME/settings.json"
else
  case "$HOME" in "$STATUS_TEST_DIR"/store/.agy-query-*) ;; *) exit 1 ;; esac
  agy="$HOME/.gemini/antigravity-cli"
  test "$(cat "$agy/settings.json")" = active-session-ready
  token="$agy/antigravity-oauth-token-unified"
  case "$(cat "$token")" in
    *alpha@example.test*) name=alpha ;;
    *beta@example.test*) name=beta ;;
    *) exit 1 ;;
  esac
  touch "$STATUS_TEST_DIR/$name-started"
  i=0
  while [ ! -f "$STATUS_TEST_DIR/alpha-started" ] || [ ! -f "$STATUS_TEST_DIR/beta-started" ]; do
    i=$((i+1))
    test "$i" -lt 100
    sleep 0.03
  done
  printf '{"email":"%s@example.test","token":"new"}' "$name" > "$token"
fi
printf '%s\n' '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Models","buckets":[{"window":"weekly","remaining_fraction":0.5}]}]}}}'
`
	if err := os.WriteFile(exe, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CLI_PATH", exe)

	var output strings.Builder
	if err := printAntigravityStatuses(&output, a); err != nil {
		t.Fatal(err)
	}
	active, err := readAuth(a.activeTokenPath())
	if err != nil || string(active) != `{"email":"active@example.test","token":"old"}` {
		t.Fatal("saved queries modified active login")
	}
	saved, err := a.saved()
	if err != nil || len(saved) != 2 {
		t.Fatalf("unexpected saved accounts: %v", err)
	}
	for _, account := range saved {
		if !strings.Contains(string(account.tokenData), `"token":"new"`) ||
			!strings.Contains(output.String(), account.email) {
			t.Fatal("isolated account did not update its own token")
		}
	}
	if !strings.HasPrefix(output.String(), "* active@example.test (system)") {
		t.Fatal("active account was not rendered first")
	}
}

// A warm active session must not serialize the saved-account subprocess.
// The refresh case proves a failed speculative query retries only after the
// active process actually updates the companion snapshot.
func TestStatusAntigravityWarmSessionParallel(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("refresh=%t", refresh), func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			a := antigravityStore{root: filepath.Join(dir, "store"), activeHome: filepath.Join(dir, "system")}
			t.Setenv("ANTIGRAVITY_HOME", a.activeHome)
			t.Setenv("STATUS_TEST_DIR", dir)
			t.Setenv("REFRESH_SESSION", strconv.FormatBool(refresh))
			activeToken := []byte(`{"email":"active@example.test","token":"active-original"}`)
			if err := writeAuth(a.activeTokenPath(), activeToken, nil); err != nil {
				t.Fatal(err)
			}
			if err := writeAuth(filepath.Join(a.activeHome, "settings.json"), []byte("warm"), nil); err != nil {
				t.Fatal(err)
			}
			saved, err := parseAntigravityLogin([]byte(`{"email":"saved@example.test","token":"saved-original"}`))
			if err != nil {
				t.Fatal(err)
			}
			id, err := a.archive(saved)
			if err != nil {
				t.Fatal(err)
			}
			exe := filepath.Join(dir, "agy")
			fake := `#!/bin/sh
set -eu
if [ -n "${ANTIGRAVITY_HOME:-}" ]; then
  touch "$STATUS_TEST_DIR/active-started"
  i=0
  while [ ! -f "$STATUS_TEST_DIR/saved-started" ]; do
    i=$((i+1)); test "$i" -lt 100; sleep 0.02
  done
  if [ "$REFRESH_SESSION" = true ]; then
    printf refreshed > "$ANTIGRAVITY_HOME/settings.json"
  fi
else
  agy="$HOME/.gemini/antigravity-cli"
  token="$agy/antigravity-oauth-token-unified"
  grep -q saved-original "$token"
  case "$(cat "$agy/settings.json")" in
    warm)
      touch "$STATUS_TEST_DIR/saved-started"
      i=0
      while [ ! -f "$STATUS_TEST_DIR/active-started" ]; do
        i=$((i+1)); test "$i" -lt 100; sleep 0.02
      done
      if [ "$REFRESH_SESSION" = true ]; then
        echo "session needs refresh" >&2
        exit 1
      fi
      ;;
    refreshed)
      test "$REFRESH_SESSION" = true
      touch "$STATUS_TEST_DIR/retried"
      ;;
    *) exit 1 ;;
  esac
  printf '%s' '{"email":"saved@example.test","token":"saved-new"}' > "$token"
fi
printf '%s\n' '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Models","buckets":[{"window":"weekly","remaining_fraction":0.5}]}]}}}'
`
			if err := os.WriteFile(exe, []byte(fake), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ANTIGRAVITY_CLI_PATH", exe)
			var output strings.Builder
			if err := printAntigravityStatuses(&output, a); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(output.String(), "* active@example.test") ||
				!strings.Contains(output.String(), "saved@example.test") {
				t.Fatalf("wrong output: %s", output.String())
			}
			current, err := readAuth(a.activeTokenPath())
			if err != nil || !bytes.Equal(current, activeToken) {
				t.Fatal("active token changed")
			}
			updated, err := readAuth(a.profileTokenPath(id))
			if err != nil || !strings.Contains(string(updated), "saved-new") {
				t.Fatal("saved token not updated")
			}
			_, err = os.Stat(filepath.Join(dir, "retried"))
			if (err == nil) != refresh {
				t.Fatalf("unexpected retry: %v", err)
			}
		})
	}
}
