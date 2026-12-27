package core

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

type progressWriter struct {
	bytes.Buffer
	seen chan string
}

func (w *progressWriter) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	select {
	case w.seen <- string(p):
	default:
	}
	return n, err
}

func TestStatusProgressShowsAllAccountsAndFields(t *testing.T) {
	s := statusFixture(t, 2)
	accounts, err := s.listedAccounts()
	if err != nil {
		t.Fatal(err)
	}
	login, err := parseAntigravityLogin([]byte(`{"email":"agy@example.test","token":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	agy := []savedAntigravityLogin{{"system", login}}
	out := &progressWriter{seen: make(chan string, 100)}
	waitFor := func(match func(string) bool) error {
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case frame := <-out.seen:
				if match(frame) {
					return nil
				}
			case <-timer.C:
				return fmt.Errorf("expected progress frame not received")
			}
		}
	}
	run := func(final io.Writer, q *statusQueries) error {
		if err := waitFor(func(s string) bool {
			return strings.Contains(s, "account0@example.test") &&
				strings.Contains(s, "account1@example.test") && strings.Contains(s, "agy@example.test") &&
				strings.Contains(s, "5-hour: Loading... |")
		}); err != nil {
			return err
		}
		// Secondary account finishes first; show its quota while details load.
		q.codexProgress(accounts[1].id, codexStatusResult{quota: quotaStatus{plan: "pro", Primary: &quotaWindow{Remaining: 75}}, quotaReady: true})
		if err := waitFor(func(s string) bool {
			return strings.Contains(s, "75% remaining") && strings.Contains(s, "Reset credits: Loading...")
		}); err != nil {
			return err
		}
		// At least one later spinner character must appear.
		if err := waitFor(func(s string) bool {
			return strings.Contains(s, "Loading... /") || strings.Contains(s, "Loading... -") || strings.Contains(s, "Loading... \\")
		}); err != nil {
			return err
		}
		q.agyProgress("system", antigravityStatusResult{status: antigravityStatus{Windows: []antigravityWindow{{Label: "Weekly", Remaining: 50}}}})
		if err := waitFor(func(s string) bool { return strings.Contains(s, "50% remaining") && strings.Contains(s, "Loading...") }); err != nil {
			return err
		}
		fmt.Fprintln(final, "final exact output")
		return nil
	}
	if err := runStatusProgress(out, func() (int, int) { return 40, 120 }, 40, 120, accounts, agy, true, newStatusQueries(), run); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "final exact output\n") || !strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("unexpected terminal output: %q", out.String())
	}
}

func TestStatusProgressNonTTYAndSmallPane(t *testing.T) {
	s := statusFixture(t, 2)
	accounts, err := s.listedAccounts()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	run := func(w io.Writer, q *statusQueries) error {
		if q.codexProgress != nil || q.agyProgress != nil {
			return fmt.Errorf("unexpected progress callback")
		}
		fmt.Fprintln(w, "plain")
		return nil
	}
	if err := withStatusProgress(&out, accounts, nil, false, run); err != nil {
		t.Fatal(err)
	}
	if err := runStatusProgress(&out, func() (int, int) { return 3, 80 }, 3, 80, accounts, nil, false, newStatusQueries(), run); err != nil {
		t.Fatal(err)
	}
	if out.String() != "plain\nplain\n" {
		t.Fatalf("unexpected plain output: %q", out.String())
	}
}

func TestRedrawFrameDoesNotWrapOrEmitControlCharacters(t *testing.T) {
	got, lines := redrawFrame("abc\x1b\r中中中\nwide\n", 8)
	if got != "abc中中\nwide\n" || lines != 2 {
		t.Fatalf("unexpected frame: %q (%d)", got, lines)
	}
}
