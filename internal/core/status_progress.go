package core

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zouzonghua/agent-usage/internal/platform"
)

type statusProgress struct {
	mu      sync.Mutex
	codex   map[string]codexStatusResult
	agy     map[string]antigravityStatusResult
	changed chan struct{}
}

func (p *statusProgress) notify() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

func (p *statusProgress) frame(codex []savedLogin, agy []savedAntigravityLogin, combined bool, spin byte) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out bytes.Buffer
	var section io.Writer = &out
	loading := fmt.Sprintf("Loading... %c", spin)
	if combined && len(codex) > 0 {
		fmt.Fprintln(&out, "Codex")
		section = newIndentWriter(&out, "  ")
	}
	for i, account := range codex {
		if i > 0 {
			fmt.Fprintln(section)
		}
		printCodexStatusEntry(section, account, p.codex[account.id], loading)
	}
	if combined && len(agy) > 0 {
		if len(codex) > 0 {
			fmt.Fprintln(&out)
		}
		fmt.Fprintln(&out, "Antigravity")
		section = newIndentWriter(&out, "  ")
	}
	for i, account := range agy {
		if i > 0 {
			fmt.Fprintln(section)
		}
		var result *antigravityStatusResult
		if value, ok := p.agy[account.id]; ok {
			result = &value
		}
		printAGYStatusEntry(section, account, result, loading)
	}
	return out.String()
}

// redrawFrame occupies only its own lines, never the alternate screen or
// preceding scrollback. Keep each line strictly shorter than the terminal
// width; count non-ASCII conservatively as two display cells.
func redrawFrame(value string, cols int) (string, int) {
	if cols < 2 {
		return "", 0
	}
	lines := strings.Split(strings.TrimSuffix(value, "\n"), "\n")
	var b strings.Builder
	for _, line := range lines {
		used := 0
		for _, r := range line {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				continue
			}
			width := 1
			if r > 127 {
				width = 2
			}
			if used+width >= cols {
				break
			}
			b.WriteRune(r)
			used += width
		}
		b.WriteByte('\n')
	}
	return b.String(), len(lines)
}

func withStatusProgress(output io.Writer, codex []savedLogin, agy []savedAntigravityLogin, combined bool, run func(io.Writer, *statusQueries) error) error {
	file, ok := output.(*os.File)
	q := newStatusQueries()
	if !ok || os.Getenv("TERM") == "" || os.Getenv("TERM") == "dumb" {
		return run(output, q)
	}
	rows, cols := platform.TerminalSize(file)
	if rows < 3 || cols < 12 {
		return run(output, q)
	}
	return runStatusProgress(output, func() (int, int) { return platform.TerminalSize(file) }, rows, cols, codex, agy, combined, q, run)
}

func runStatusProgress(output io.Writer, size func() (int, int), rows, cols int, codex []savedLogin, agy []savedAntigravityLogin, combined bool, q *statusQueries, run func(io.Writer, *statusQueries) error) error {
	p := &statusProgress{codex: make(map[string]codexStatusResult), agy: make(map[string]antigravityStatusResult), changed: make(chan struct{}, 1)}
	initial, lines := redrawFrame(p.frame(codex, agy, combined, '|'), cols)
	// Avoid manipulating scrollback if the dashboard is larger than the
	// visible terminal. Static streaming remains usable in small tmux panes.
	if lines >= rows {
		return run(output, q)
	}
	q.codexProgress = func(id string, value codexStatusResult) { p.mu.Lock(); p.codex[id] = value; p.mu.Unlock(); p.notify() }
	q.agyProgress = func(id string, value antigravityStatusResult) {
		p.mu.Lock()
		p.agy[id] = value
		p.mu.Unlock()
		p.notify()
	}
	fmt.Fprint(output, initial)
	var final bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- run(&final, q) }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	const spinner = "|/-\\"
	index := 0
	redraw := true
	for {
		select {
		case err := <-done:
			r, c := size()
			if redraw && r == rows && c == cols {
				fmt.Fprintf(output, "\x1b[%dA\r\x1b[J", lines)
			}
			// All output goes through the same formatter as noninteractive
			// status. Final output is never clipped to the terminal size.
			io.Copy(output, &final)
			return err
		case <-ticker.C:
			index = (index + 1) % len(spinner)
		case <-p.changed:
		}
		if !redraw {
			continue
		}
		r, c := size()
		if r != rows || c != cols {
			redraw = false
			continue
		}
		frame, count := redrawFrame(p.frame(codex, agy, combined, spinner[index]), cols)
		if count >= rows {
			redraw = false
			continue
		}
		fmt.Fprintf(output, "\x1b[%dA\r\x1b[J%s", lines, frame)
		lines = count
	}
}
