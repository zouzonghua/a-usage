package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func runAGYBridge(request bridgeRequest, out io.Writer) error {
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
	if !inspectAccountInventory(s, a).compatibleFor("antigravity") {
		return writeAuthBridgeFailure(out, "legacyIncompatible")
	}
	exe := request.Executable
	info, err := os.Stat(exe)
	if !filepath.IsAbs(exe) || filepath.Base(exe) != "agy" || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return writeAuthBridgeFailure(out, "agyMissing")
	}
	id := request.ProfileID
	path := a.activeTokenPath()
	if id != "system" {
		if !profileID.MatchString(id) {
			return writeAuthBridgeFailure(out, "credentialsChanged")
		}
		path = a.profileTokenPath(id)
	}
	data, err := readAuth(path)
	if err != nil || len(request.Payload) == 0 || !bytes.Equal(data, request.Payload) {
		return writeAuthBridgeFailure(out, "credentialsChanged")
	}
	account, err := parseAntigravityLogin(data)
	if err != nil {
		return writeAuthBridgeFailure(out, "invalidAuth")
	}
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signals, 15*time.Second)
	defer cancel()
	status, err := fetchAntigravityStatusForAccountWith(a, savedAntigravityLogin{id, account}, func(home string) (antigravityStatus, []byte, error) {
		return fetchAntigravityStatusAt(ctx, exe, home)
	})
	if err != nil {
		switch {
		case ctx.Err() == context.DeadlineExceeded:
			return writeAuthBridgeFailure(out, "timeout")
		case ctx.Err() != nil:
			return writeAuthBridgeFailure(out, "cancelled")
		case strings.HasPrefix(err.Error(), "Antigravity not logged in"):
			return writeAuthBridgeFailure(out, "unauthorized")
		default:
			return writeAuthBridgeFailure(out, "agyUnavailable")
		}
	}
	for i := range status.Windows {
		reset, err := time.Parse(time.RFC3339Nano, status.Windows[i].ResetAt)
		if err != nil || reset.Unix() <= 0 {
			status.Windows[i].ResetAt = ""
		}
	}
	return json.NewEncoder(out).Encode(bridgeResponse{Result: status})
}
