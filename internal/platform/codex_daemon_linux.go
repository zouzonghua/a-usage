package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const daemonStopTimeout = 320 * time.Second // upstream grace can be up to 300s

// QuiesceCodex stops only Codex's official managed daemon under the exact
// credential home. An external TERM/INT can leave an interactive terminal in
// raw keyboard mode, so an active or unverifiable frontend is never signaled.
func QuiesceCodex(home string) error {
	home, err := canonicalHome(home)
	if err != nil {
		return err
	}
	records, err := readDaemonRecords(home)
	if err != nil {
		return err
	}
	backend, clients, err := scopedCodexProcesses(home, records)
	if err != nil {
		return err
	}
	if !records.present && !backend {
		if len(clients) != 0 {
			return remainingCodexClients(clients)
		}
		// No scoped client, daemon PID record or control socket: older Codex
		// installations need not support daemon commands to switch safely.
		return nil
	}
	executable, err := exec.LookPath("codex")
	if err != nil {
		return errors.New("cannot stop the managed Codex daemon: codex is not in PATH; credentials unchanged")
	}
	interrupted, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(interrupted, daemonStopTimeout)
	defer cancel()
	fmt.Fprintln(os.Stderr, "Stopping managed Codex daemon (this may interrupt running work)...")
	if err := stopCodexDaemon(ctx, executable, home); err != nil {
		return err
	}
	// The supported lifecycle command should have stopped the backend. Do
	// not continue if a frontend/backend appeared or the endpoint is live.
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := verifyDaemonStopped(home)
		if err == nil || !time.Now().Before(deadline) {
			return err
		}
		if interrupted.Err() != nil {
			return errors.New("daemon verification canceled; credentials unchanged")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type daemonRecords struct {
	backend, updater map[int]bool
	present          bool
}

func controlSocket(home string) string {
	return filepath.Join(home, "app-server-control", "app-server-control.sock")
}

func readDaemonRecords(home string) (daemonRecords, error) {
	records := daemonRecords{backend: map[int]bool{}, updater: map[int]bool{}}
	// Never follow a linked lifecycle state/control directory into another home.
	for _, name := range []string{"app-server-daemon", "app-server-control"} {
		info, err := os.Lstat(filepath.Join(home, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return records, err
		}
		if !info.IsDir() {
			return records, errors.New("invalid Codex daemon directory; credentials unchanged")
		}
	}
	for _, file := range []struct {
		name string
		pids map[int]bool
	}{
		{"app-server.pid", records.backend},
		{"daemon.pid", records.backend},
		{"app-server-updater.pid", records.updater},
		{"daemon-updater.pid", records.updater},
	} {
		path := filepath.Join(home, "app-server-daemon", file.name)
		data, err := readBounded(path, 64<<10)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return records, fmt.Errorf("cannot inspect Codex daemon PID record: %w", err)
		}
		records.present = true
		if len(bytes.TrimSpace(data)) == 0 {
			// The daemon can reserve a PID record while starting.
			continue
		}
		var record struct {
			PID int `json:"pid"`
		}
		if json.Unmarshal(data, &record) != nil {
			// Accept a PID-only legacy record as evidence, not authority.
			record.PID, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if record.PID <= 0 {
			return records, errors.New("invalid Codex daemon PID record; credentials unchanged")
		}
		file.pids[record.PID] = true
	}
	info, err := os.Lstat(controlSocket(home))
	if err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return records, errors.New("invalid Codex daemon control socket; credentials unchanged")
		}
		records.present = true
	} else if !os.IsNotExist(err) {
		return records, err
	}
	return records, nil
}

// Read process metadata only after verifying the candidate is owned by this
// user. Never expose command-line arguments or process environment values.
func scopedCodexProcesses(home string, records daemonRecords) (bool, []int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, nil, err
	}
	uid := strconv.Itoa(os.Getuid())
	var backend bool
	var clients []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || pid == os.Getpid() {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		nameData, err := os.ReadFile(filepath.Join(dir, "comm"))
		if os.IsNotExist(err) || errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return false, nil, err
		}
		name := strings.TrimSpace(string(nameData))
		// Current standalone codex and historical native npm binary names.
		if name != "codex" && name != "codex-tui" &&
			!strings.HasPrefix(name, "codex-x86_64") && !strings.HasPrefix(name, "codex-aarch64") {
			continue
		}
		process, ok, err := readTrackedProcess(pid, uid, name)
		if err != nil {
			return false, nil, err
		}
		if !ok {
			continue
		}
		env, envErr := readBounded(filepath.Join(dir, "environ"), 1<<20)
		var scope string
		if envErr == nil {
			scope, envErr = processCodexHome(env, dir)
		}
		args, argsErr := readBounded(filepath.Join(dir, "cmdline"), 1<<20)
		current, alive, err := readTrackedProcess(pid, uid, name)
		if err != nil {
			return false, nil, err
		}
		if !alive || current != process {
			continue
		}
		if envErr != nil {
			return false, nil, fmt.Errorf("cannot verify the CODEX_HOME of Codex process %d; exit it normally before retrying", pid)
		}
		if scope != home {
			continue
		}
		if argsErr != nil {
			return false, nil, fmt.Errorf("cannot verify the role of Codex process %d; exit it normally before retrying", pid)
		}
		argv := strings.Split(strings.TrimRight(string(args), "\x00"), "\x00")
		if records.backend[pid] && isDaemonBackend(argv) {
			backend = true
			continue
		}
		if records.updater[pid] && len(argv) >= 4 && argv[1] == "app-server" &&
			argv[2] == "daemon" && argv[3] == "pid-update-loop" {
			backend = true
			continue
		}
		clients = append(clients, pid)
	}
	return backend, clients, nil
}

func isDaemonBackend(argv []string) bool {
	if len(argv) < 2 || argv[1] != "app-server" {
		return false
	}
	for i, arg := range argv[2:] {
		if arg == "--listen" && i+3 < len(argv) && argv[i+3] == "unix://" {
			return true
		}
	}
	return false
}

func processCodexHome(env []byte, procDir string) (string, error) {
	var codexHome, home string
	var codexSeen, homeSeen bool
	for _, entry := range bytes.Split(env, []byte{0}) {
		key, value, ok := bytes.Cut(entry, []byte{'='})
		if !ok {
			continue
		}
		switch string(key) {
		case "CODEX_HOME":
			if codexSeen && codexHome != string(value) {
				return "", errors.New("ambiguous CODEX_HOME")
			}
			codexHome = string(value)
			codexSeen = true
		case "HOME":
			if homeSeen && home != string(value) {
				return "", errors.New("ambiguous HOME")
			}
			home = string(value)
			homeSeen = true
		}
	}
	if codexHome == "" {
		if home == "" {
			return "", errors.New("missing home environment")
		}
		codexHome = filepath.Join(home, ".codex")
	}
	if !filepath.IsAbs(codexHome) {
		cwd, err := os.Readlink(filepath.Join(procDir, "cwd"))
		if err != nil {
			return "", err
		}
		codexHome = filepath.Join(cwd, codexHome)
	}
	return canonicalHome(codexHome)
}

// Resolve symlink aliases, including existing parents of a not-yet-created home.
func canonicalHome(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if _, err := os.Lstat(path); err == nil {
		return "", errors.New("cannot resolve Codex home")
	} else if !os.IsNotExist(err) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", errors.New("cannot resolve Codex home")
	}
	resolved, err := canonicalHome(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}

func remainingCodexClients(pids []int) error {
	return fmt.Errorf("Codex processes %v remain open for this CODEX_HOME; exit normally and retry (credentials unchanged)", pids)
}

func verifyDaemonStopped(home string) error {
	records, err := readDaemonRecords(home)
	if err != nil {
		return err
	}
	backend, clients, err := scopedCodexProcesses(home, records)
	if err != nil {
		return err
	}
	if len(clients) != 0 {
		return remainingCodexClients(clients)
	}
	if backend {
		return errors.New("managed Codex daemon still running; credentials unchanged")
	}
	// An absent socket is definitive; do not require AF_UNIX access then.
	info, err := os.Lstat(controlSocket(home))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return errors.New("cannot verify Codex daemon control socket; credentials unchanged")
	}
	conn, err := net.DialTimeout("unix", controlSocket(home), 300*time.Millisecond)
	if err == nil {
		conn.Close()
		return errors.New("Codex daemon control socket is still live; credentials unchanged")
	}
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return errors.New("cannot verify Codex daemon stopped; credentials unchanged")
	}
	return nil
}

func readBounded(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("invalid metadata file")
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if int64(len(data)) > max {
		return nil, errors.New("metadata exceeds size limit")
	}
	return data, err
}

type daemonOutput struct{ buf bytes.Buffer }

func (b *daemonOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 64<<10 {
		return 0, errors.New("daemon response exceeds size limit")
	}
	return b.buf.Write(p)
}

func stopCodexDaemon(ctx context.Context, executable, home string) error {
	cmd := exec.CommandContext(ctx, executable, "app-server", "daemon", "stop")
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "CODEX_HOME", "OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN", "CODEX_EXEC_SERVER_URL":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "CODEX_HOME="+home)
	cmd.Dir = home
	cmd.WaitDelay = 2 * time.Second
	var out daemonOutput
	cmd.Stdout = &out
	// Diagnostics can include configuration details. Report the exit status,
	// never arbitrary child stdout/stderr or credential values.
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errors.New("managed Codex daemon stop timed out or was canceled; credentials unchanged")
		}
		return fmt.Errorf("managed Codex daemon stop failed (%w); credentials unchanged", err)
	}
	var response struct {
		Status     string `json:"status"`
		SocketPath string `json:"socketPath"`
	}
	if err := json.Unmarshal(out.buf.Bytes(), &response); err != nil ||
		(response.Status != "stopped" && response.Status != "notRunning") ||
		response.SocketPath != controlSocket(home) {
		return errors.New("unverified managed Codex daemon stop response; credentials unchanged")
	}
	return nil
}
