package core

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zouzonghua/agent-usage/internal/platform"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const helpText = `Usage: %s <command> [options]

  status [--json]       Show usage
  accounts              List accounts
  login [id]            Add or reauthorize an account
  import [home-path]    Import a login
  switch <id>           Switch account
  remove <id>           Remove account
  update                Update CLI
  --version             Show version
  help [command]        Show help

  -p, --provider <name>  codex | antigravity
  -h, --help            Show help
`

var commandHelp = map[string]string{
	"status":   "status [--json]\nWithout -p, display usage for both providers. --json returns the active account of the selected provider (Codex by default) for automation.",
	"accounts": "accounts\nWithout -p, group accounts by provider. A leading * marks each active login. Use the saved account UUID with switch or remove.",
	"import":   "import [home-path]\nImport Codex auth.json or an Antigravity token directory. Defaults to the selected provider's current login (Codex by default).",
	"login":    "login [--browser] [id]\nChoose a provider interactively or pass -p. Codex uses device authorization by default; use --browser for browser login or [id] to reauthorize. Antigravity can use --no-browser.",
	"remove":   "remove <id>\nAutomatically find the provider from a saved account UUID. Pass -p if the UUID belongs to both providers. Switch away from the account before removing it.",
	"update":   "update [--beta] [--check]\nLinux only. Use the stable channel by default. Select Beta with --beta or check without installing with --check. On macOS, update the app instead.",
	"switch":   "switch <id>\nAutomatically find the provider from a saved account UUID (case-insensitive). Only that provider's active login changes. Pass -p if the UUID belongs to both providers. system selects the current login of the selected provider (Codex by default). Linux Codex stops its scoped managed daemon first and refuses to replace credentials if sessions remain open. Antigravity closes its processes (SIGTERM, then SIGKILL after 3s). On macOS, restart existing sessions manually.",
	"help":     "help [command]\nShow general help or a command's help. You can also use <command> --help.",
}

func Main() {
	name := filepath.Base(os.Args[0])
	if err := run(name, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		os.Exit(1)
	}
}

func run(name string, args []string) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "help" || helpFlag(args[0]))) {
		fmt.Printf(helpText, name)
		return nil
	}
	command := args[0]
	if command == "__bridge" && len(args) == 1 {
		return runBridge(os.Stdin, os.Stdout, usageClient)
	}
	if len(args) == 2 && (command == "help" || helpFlag(args[1])) {
		topic := command
		if command == "help" {
			topic = args[1]
		}
		if page, ok := commandHelp[topic]; ok {
			fmt.Printf("Usage: %s %s\n", name, page)
			return nil
		}
		return errors.New("unknown help topic; run --help")
	}
	if len(args) == 1 && command == "--version" {
		fmt.Println(version)
		return nil
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return errors.New("account commands are supported on Linux and macOS")
	}
	if command == "update" {
		if runtime.GOOS == "darwin" {
			return errors.New("update the macOS app using Check for Updates; the installed CLI uses its bundled binary")
		}
		return runUpdate(args[1:])
	}
	provider, explicitProvider, commandArgs, err := parseProviderFlag(args)
	if err != nil {
		return err
	}
	if len(commandArgs) == 0 {
		return errors.New("invalid command or arguments; run --help")
	}
	args = commandArgs
	command = args[0]
	if err := validateArgs(args); err != nil {
		return err
	}
	s, err := newStore()
	if err != nil {
		return err
	}
	lock, err := s.lock()
	if err != nil {
		return err
	}
	defer lock.Close()

	// The macOS GUI can still read older profile layouts and API-key accounts.
	// Refuse ambiguous access before any credential mutation. Explicit provider
	// selection allows a compatible provider to remain usable.
	if runtime.GOOS == "darwin" && !explicitProvider &&
		((command == "status" && len(args) == 1) || command == "accounts") {
		if err := verifySharedLayout(s, ""); err != nil {
			return err
		}
	}

	if !explicitProvider && command == "status" && len(args) == 1 {
		return printAllProviderStatuses(os.Stdout, s, usageClient)
	}
	if !explicitProvider && command == "accounts" && len(args) == 1 {
		return printAllProviderAccounts(os.Stdout, s)
	}
	if command == "switch" || command == "remove" {
		resolved, id, err := resolveAccountTarget(s, newAntigravityStore(s), args[1], provider, explicitProvider)
		if err != nil {
			return err
		}
		provider, args[1] = resolved, id
	}
	if !explicitProvider && command == "login" {
		selected, err := selectLoginProvider(os.Stdin, os.Stdout)
		if err != nil {
			return err
		}
		provider = selected
	}

	if runtime.GOOS == "darwin" {
		if err := verifySharedLayout(s, provider); err != nil {
			return err
		}
		if command == "remove" {
			return removeSharedCLIAccount(s, provider, args[1])
		}
	}
	if provider == "antigravity" {
		return runAntigravityCommand(s, args)
	}

	switch command {
	case "status":
		if len(args) == 1 {
			return printAllStatuses(os.Stdout, s, usageClient)
		}
		status, err := fetchQuota(s, usageClient, renew)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(status)
	case "accounts":
		return printAccounts(os.Stdout, s)
	case "import":
		path := s.active
		if len(args) == 2 {
			path = filepath.Join(args[1], "auth.json")
		}
		data, err := readAuth(path)
		if err != nil {
			return err
		}
		account, err := parseLogin(data)
		if err != nil {
			return err
		}
		id, err := s.archive(account)
		if err != nil {
			return err
		}
		fmt.Printf("Saved %s\n", account.label(id))
	case "login":
		return s.loginWithArgs(args[1:])
	case "remove":
		return s.removeSaved(args[1])
	case "switch":
		if runtime.GOOS == "linux" {
			account, changed, err := s.switchCodexSafely(args[1], platform.QuiesceCodex)
			if err != nil {
				return err
			}
			if !changed {
				fmt.Printf("Already active: %s.\n", account.label(args[1]))
				return nil
			}
			fmt.Printf("Active file-based login: %s. Start a new Codex session.\n", account.label(args[1]))
			return nil
		}
		if err := s.switchTargetAvailable(args[1]); err != nil {
			return err
		}
		account, err := s.activate(args[1])
		if err != nil {
			return err
		}
		if runtime.GOOS == "darwin" {
			fmt.Printf("Active file-based login: %s. Restart any existing Codex sessions manually.\n", account.label(args[1]))
			return nil
		}
		fmt.Printf("Active file-based login: %s. Start a new Codex session.\n", account.label(args[1]))
	}
	return nil
}

func helpFlag(value string) bool { return value == "--help" || value == "-h" }

func selectLoginProvider(in io.Reader, out io.Writer) (string, error) {
	fmt.Fprintln(out, "Select provider to log in:")
	fmt.Fprintln(out, "  1) Codex")
	fmt.Fprintln(out, "  2) Antigravity")
	fmt.Fprint(out, "Enter choice [1-2]: ")

	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	choice := strings.ToLower(strings.TrimSpace(line))
	switch choice {
	case "1", "codex":
		return "codex", nil
	case "2", "antigravity", "agy":
		return "antigravity", nil
	case "":
		return "", errors.New("no provider selected; pass -p codex or -p antigravity, or choose 1-2")
	default:
		return "", fmt.Errorf("invalid provider selection %q; expected 1 or 2", choice)
	}
}

func parseProviderFlag(args []string) (string, bool, []string, error) {
	provider := "codex"
	explicit := false
	var filtered []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--provider" || arg == "-p" {
			if i+1 >= len(args) {
				return "", false, nil, errors.New("missing value for --provider; expected codex or antigravity")
			}
			value := strings.ToLower(strings.TrimSpace(args[i+1]))
			if value != "codex" && value != "antigravity" {
				return "", false, nil, errors.New("invalid provider; expected codex or antigravity")
			}
			provider = value
			explicit = true
			i++
			continue
		}
		if strings.HasPrefix(arg, "--provider=") {
			value := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--provider=")))
			if value != "codex" && value != "antigravity" {
				return "", false, nil, errors.New("invalid provider; expected codex or antigravity")
			}
			provider = value
			explicit = true
			continue
		}
		filtered = append(filtered, arg)
	}
	return provider, explicit, filtered, nil
}

func validateArgs(args []string) error {
	switch args[0] {
	case "status":
		if len(args) == 1 || (len(args) == 2 && args[1] == "--json") {
			return nil
		}
	case "accounts":
		if len(args) == 1 {
			return nil
		}
	case "login":
		return nil
	case "import":
		if len(args) <= 2 {
			return nil
		}
	case "switch":
		if len(args) == 2 {
			return nil
		}
	case "remove":
		if len(args) == 2 {
			return nil
		}
	}
	return errors.New("invalid command or arguments; run --help")
}

func (s store) listedAccounts() ([]savedLogin, error) {
	data, err := readAuth(s.active)
	if err != nil {
		return nil, err
	}
	var accounts []savedLogin
	var current login
	if data != nil {
		current, err = parseLogin(data)
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, savedLogin{"system", current})
	}
	saved, err := s.saved()
	if err != nil {
		return nil, err
	}
	for _, account := range saved {
		if !current.matches(account.login) {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

func accountMarker(id string) string {
	if id == "system" {
		return "*"
	}
	return " "
}

func printAccounts(output io.Writer, s store) error {
	accounts, err := s.listedAccounts()
	if err != nil {
		return err
	}
	for _, account := range accounts {
		label := account.id
		if account.id == "system" {
			label = "current"
		}
		fmt.Fprintf(output, "%s %s\t%s\n", accountMarker(account.id), account.id, account.label(label))
	}
	return nil
}

func printAllProviderAccounts(output io.Writer, s store) error {
	sections := 0
	if accounts, err := s.listedAccounts(); err == nil && len(accounts) > 0 {
		printSectionHeader(output, "Codex")
		if err := printAccounts(newIndentWriter(output, "  "), s); err != nil {
			return err
		}
		sections++
	}
	a := newAntigravityStore(s)
	if accounts, err := a.listedAccounts(); err == nil && len(accounts) > 0 {
		if sections > 0 {
			fmt.Fprintln(output)
		}
		printSectionHeader(output, "Antigravity")
		if err := printAntigravityAccounts(newIndentWriter(output, "  "), a); err != nil {
			return err
		}
		sections++
	}
	return nil
}

func quotaProgressBar(remaining int) string {
	const width = 10
	if remaining < 0 {
		remaining = 0
	} else if remaining > 100 {
		remaining = 100
	}
	filled := (remaining*width + 50) / 100
	return "[" + strings.Repeat("█", filled) + strings.Repeat("░", width-filled) + "]"
}

type indentWriter struct {
	w          io.Writer
	prefix     []byte
	atLineHead bool
}

func newIndentWriter(w io.Writer, prefix string) *indentWriter {
	return &indentWriter{w: w, prefix: []byte(prefix), atLineHead: true}
}

func (iw *indentWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		if iw.atLineHead && p[0] != '\n' {
			if _, err := iw.w.Write(iw.prefix); err != nil {
				return written, err
			}
			iw.atLineHead = false
		}
		nl := strings.IndexByte(string(p), '\n')
		if nl < 0 {
			n, err := iw.w.Write(p)
			return written + n, err
		}
		n, err := iw.w.Write(p[:nl+1])
		written += n
		if err != nil {
			return written, err
		}
		iw.atLineHead = true
		p = p[nl+1:]
	}
	return written, nil
}

func printSectionHeader(output io.Writer, title string) {
	if f, ok := output.(*os.File); ok && os.Getenv("NO_COLOR") == "" {
		if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprintf(output, "\x1b[1m%s\x1b[0m\n", title)
			return
		}
	}
	fmt.Fprintln(output, title)
}

func printWindow(output io.Writer, name string, window *quotaWindow) {
	if window == nil {
		fmt.Fprintf(output, "%s: unavailable\n", name)
		return
	}
	printQuotaLine(output, name, window.Remaining, window.ResetAt, time.Now())
}

func printQuotaLine(output io.Writer, label string, remaining int, resetAt string, now time.Time) {
	if reset := formatResetIn(resetAt, now); reset != "" {
		fmt.Fprintf(output, "%s: %s %d%% remaining (%s)\n", label, quotaProgressBar(remaining), remaining, reset)
		return
	}
	fmt.Fprintf(output, "%s: %s %d%% remaining\n", label, quotaProgressBar(remaining), remaining)
}

func formatResetIn(value string, now time.Time) string {
	reset, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || reset.IsZero() || reset.Unix() <= 0 {
		return ""
	}
	diff := reset.Sub(now)
	if diff <= 0 {
		return "Resets now"
	}
	totalMinutes := int(diff.Minutes())
	if totalMinutes >= 24*60 {
		days := totalMinutes / (24 * 60)
		hours := (totalMinutes % (24 * 60)) / 60
		return fmt.Sprintf("Resets in %dd %dh", days, hours)
	}
	hours := totalMinutes / 60
	minutes := totalMinutes % 60
	return fmt.Sprintf("Resets in %dh %dm", hours, minutes)
}

func localResetTime(value string) string {
	reset, _ := time.Parse(time.RFC3339, value)
	return localStatusTime(reset)
}

func localStatusTime(value time.Time) string {
	if value.IsZero() {
		return "unavailable"
	}
	return value.Local().Format("2006-01-02 15:04:05 MST (-07:00)")
}
