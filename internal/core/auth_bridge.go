package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// Authentication bridges operate only on a private staging directory created
// by the native app. Final account writes remain under the existing UI store
// until compatibility of the full account catalog is established.
func stagedAuthHome(path string) (string, error) {
	s, err := newStore()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) || !profileID.MatchString(filepath.Base(path)) {
		return "", errors.New("invalid staged home")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("invalid staged home")
	}
	parent, err := filepath.EvalSymlinks(filepath.Join(s.root, "staging"))
	if err != nil {
		return "", errors.New("invalid staged home")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Dir(resolved) != parent {
		return "", errors.New("invalid staged home")
	}
	return resolved, nil
}

func stagedCodexExecutable(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Base(path) != "codex" {
		return "", errors.New("missing Codex executable")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", errors.New("missing Codex executable")
	}
	return path, nil
}

func runAuthBridge(request bridgeRequest, out io.Writer) error {
	home, err := stagedAuthHome(request.StagingHome)
	if err != nil {
		return writeAuthBridgeFailure(out, "invalidStaging")
	}
	executable, err := stagedCodexExecutable(request.Executable)
	if err != nil {
		return writeAuthBridgeFailure(out, "codexMissing")
	}
	timeout := 30 * time.Second
	if request.Operation == "authLogin" {
		timeout = 5 * time.Minute
	}
	if request.TimeoutMillis > 0 && request.TimeoutMillis < timeout.Milliseconds() {
		timeout = time.Duration(request.TimeoutMillis) * time.Millisecond
	}
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signals, timeout)
	defer cancel()
	path := filepath.Join(home, "auth.json")
	var original login
	if request.Operation == "authRefresh" {
		data, err := readAuth(path)
		if err != nil {
			return writeAuthBridgeFailure(out, "invalidAuth")
		}
		original, err = parseLogin(data)
		if err != nil {
			return writeAuthBridgeFailure(out, "invalidAuth")
		}
		err = runCodexRefreshAt(ctx, executable, home)
	} else {
		err = runCodexLoginAt(ctx, executable, home, true, nil, io.Discard, io.Discard)
	}
	if err != nil {
		switch {
		case ctx.Err() == context.DeadlineExceeded:
			return writeAuthBridgeFailure(out, "timeout")
		case ctx.Err() != nil:
			return writeAuthBridgeFailure(out, "cancelled")
		case errors.Is(err, errAuthRequired):
			return writeAuthBridgeFailure(out, "unauthorized")
		case request.Operation == "authLogin":
			return writeAuthBridgeFailure(out, "loginFailed")
		default:
			return writeAuthBridgeFailure(out, "authUnavailable")
		}
	}
	data, err := readAuth(path)
	if err != nil {
		return writeAuthBridgeFailure(out, "invalidAuth")
	}
	updated, err := parseLogin(data)
	if err != nil || (!updated.expiry.IsZero() && !updated.expiry.After(time.Now())) {
		return writeAuthBridgeFailure(out, "unauthorized")
	}
	if request.Operation == "authRefresh" {
		if !original.matches(updated) {
			return writeAuthBridgeFailure(out, "identityMismatch")
		}
		if original.token == updated.token {
			return writeAuthBridgeFailure(out, "unauthorized")
		}
	}
	return json.NewEncoder(out).Encode(bridgeResponse{Result: true})
}

func writeAuthBridgeFailure(out io.Writer, kind string) error {
	return json.NewEncoder(out).Encode(bridgeResponse{Error: &bridgeError{Kind: kind}})
}
