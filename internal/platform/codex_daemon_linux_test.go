package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStopCodexDaemonResponse(t *testing.T) {
	home := t.TempDir()
	for _, tc := range []struct {
		name, body string
		success    bool
	}{
		{"stopped", `printf '{"status":"stopped","socketPath":"%s/app-server-control/app-server-control.sock"}' "$CODEX_HOME"`, true},
		{"not-running", `printf '{"status":"notRunning","socketPath":"%s/app-server-control/app-server-control.sock"}' "$CODEX_HOME"`, true},
		{"wrong-scope", `printf '{"status":"stopped","socketPath":"/wrong/socket"}'`, false},
		{"unknown", `printf '{"status":"running","socketPath":"%s/app-server-control/app-server-control.sock"}' "$CODEX_HOME"`, false},
		{"invalid", `printf 'invalid'`, false},
		{"failure", `exit 1`, false},
		{"timeout", `exec sleep 30`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe := filepath.Join(t.TempDir(), "codex")
			body := "#!/bin/sh\nset -eu\ntest \"$*\" = 'app-server daemon stop'\ntest -z \"${OPENAI_API_KEY:-}\"\n" + tc.body + "\n"
			if err := os.WriteFile(exe, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("OPENAI_API_KEY", "synthetic")
			t.Setenv("CODEX_HOME", "unrelated")
			timeout := time.Second
			if tc.name == "timeout" {
				timeout = 20 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			err := stopCodexDaemon(ctx, exe, home)
			if (err == nil) != tc.success {
				t.Fatalf("success %v: %v", tc.success, err)
			}
		})
	}
}

func TestProcessCodexHome(t *testing.T) {
	home := t.TempDir()
	explicit := filepath.Join(home, "explicit")
	for _, tc := range []struct {
		env, want string
		fail      bool
	}{
		{fmt.Sprintf("HOME=%s\x00CODEX_HOME=%s\x00", home, explicit), explicit, false},
		{fmt.Sprintf("HOME=%s\x00", home), filepath.Join(home, ".codex"), false},
		{fmt.Sprintf("HOME=%s\x00CODEX_HOME=\x00", home), filepath.Join(home, ".codex"), false},
		{"CODEX_HOME=/one\x00CODEX_HOME=/two\x00", "", true},
		{"PATH=synthetic\x00", "", true},
	} {
		got, err := processCodexHome([]byte(tc.env), "")
		if (err != nil) != tc.fail || (!tc.fail && got != tc.want) {
			t.Fatalf("unexpected scope: %q %v", got, err)
		}
	}
}
