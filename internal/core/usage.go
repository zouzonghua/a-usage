package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const usageBaseURL = "https://chatgpt.com/backend-api"
const usageURL = usageBaseURL + "/wham/usage"

var usageClient = &http.Client{
	Timeout: 20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type quotaWindow struct {
	Remaining int    `json:"remainingPercent"`
	ResetAt   string `json:"resetAt,omitempty"`
}

type quotaStatus struct {
	plan      string
	credits   *float64
	Account   string       `json:"account"`
	Primary   *quotaWindow `json:"primary,omitempty"`
	Secondary *quotaWindow `json:"secondary,omitempty"`
}

type httpStatus int

func (s httpStatus) Error() string { return fmt.Sprintf("quota request failed (HTTP %d)", s) }

func requestQuotaJSON(client *http.Client, account login, endpoint string, destination any) error {
	request, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+account.token)
	request.Header.Set("User-Agent", "CodexUsage")
	request.Header.Set("Accept", "application/json")
	if account.workspace != "" {
		request.Header.Set("ChatGPT-Account-Id", account.workspace)
	}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("could not reach the quota service")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return httpStatus(response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(destination); err != nil {
		return errors.New("invalid quota response")
	}
	return nil
}

func requestUsage(client *http.Client, account login) (quotaStatus, error) {
	return requestUsageAt(client, account, usageBaseURL)
}

func requestUsageAt(client *http.Client, account login, base string) (quotaStatus, error) {
	var payload struct {
		Plan   string `json:"plan_type"`
		Limits struct {
			Primary   rawWindow `json:"primary_window"`
			Secondary rawWindow `json:"secondary_window"`
		} `json:"rate_limit"`
		Credits struct {
			Balance json.RawMessage `json:"balance"`
		} `json:"credits"`
	}
	endpoint := "/api/codex/usage"
	if strings.Contains(base, "/backend-api") {
		endpoint = "/wham/usage"
	}
	if err := requestQuotaJSON(client, account, base+endpoint, &payload); err != nil {
		return quotaStatus{}, err
	}
	result := quotaStatus{
		Account: account.label("current"), plan: payload.Plan,
		Primary: payload.Limits.Primary.window(), Secondary: payload.Limits.Secondary.window(),
	}
	var balance json.Number
	if json.Unmarshal(payload.Credits.Balance, &balance) == nil {
		if value, err := balance.Float64(); err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
			result.credits = &value
		}
	}
	return result, nil
}

type resetSummary struct {
	AvailableCount int        `json:"availableCount"`
	NextExpiry     *time.Time `json:"nextExpiry,omitempty"`
}

func resetCount(client *http.Client, account login) (int, error) {
	result, err := resetCreditsAt(client, account, usageBaseURL)
	return result.AvailableCount, err
}

func resetCreditsAt(client *http.Client, account login, base string) (resetSummary, error) {
	var response struct {
		Available json.Number `json:"available_count"`
		Credits   []struct {
			Status string          `json:"status"`
			Expiry json.RawMessage `json:"expires_at"`
		} `json:"credits"`
	}
	if err := requestQuotaJSON(client, account, base+"/wham/rate-limit-reset-credits", &response); err != nil {
		return resetSummary{}, err
	}
	if response.Available == "" && response.Credits == nil {
		return resetSummary{}, errors.New("reset count unavailable")
	}
	var result resetSummary
	for _, credit := range response.Credits {
		if credit.Status == "available" {
			result.AvailableCount++
			date := parseUsageDate(credit.Expiry)
			if !date.IsZero() && (result.NextExpiry == nil || date.Before(*result.NextExpiry)) {
				result.NextExpiry = &date
			}
		}
	}
	available, _ := response.Available.Float64()
	result.AvailableCount = max(result.AvailableCount, int(available))
	return result, nil
}

func subscriptionExpiry(client *http.Client, account login) time.Time {
	expiry, _ := subscriptionExpiryAt(client, account, usageBaseURL)
	return expiry
}

func subscriptionExpiryAt(client *http.Client, account login, base string) (time.Time, error) {
	if account.workspace == "" {
		return time.Time{}, errors.New("subscription account unavailable")
	}
	var response struct {
		ActiveUntil json.RawMessage `json:"active_until"`
	}
	query := url.Values{"account_id": {account.workspace}}
	if err := requestQuotaJSON(client, account, base+"/subscriptions?"+query.Encode(), &response); err != nil {
		return time.Time{}, err
	}
	expiry := parseUsageDate(response.ActiveUntil)
	if expiry.IsZero() {
		return time.Time{}, errors.New("subscription expiry unavailable")
	}
	return expiry, nil
}

func parseUsageDate(raw json.RawMessage) time.Time {
	var date string
	if json.Unmarshal(raw, &date) == nil && date != "" {
		expiry, _ := time.Parse(time.RFC3339Nano, date)
		return expiry
	}
	var seconds float64
	if json.Unmarshal(raw, &seconds) == nil && seconds > 0 {
		return time.Unix(int64(seconds), int64((seconds-math.Floor(seconds))*1e9))
	}
	return time.Time{}
}

type rawWindow struct {
	Used  json.Number `json:"used_percent"`
	Reset json.Number `json:"reset_at"`
}

func (r rawWindow) window() *quotaWindow {
	if r.Used == "" && r.Reset == "" {
		return nil
	}
	used, _ := strconv.ParseFloat(string(r.Used), 64)
	window := &quotaWindow{Remaining: 100 - int(max(0, min(100, used)))}
	if seconds, err := r.Reset.Int64(); err == nil {
		if seconds > 100_000_000_000 {
			seconds /= 1000
		}
		window.ResetAt = time.Unix(seconds, 0).Local().Format(time.RFC3339)
	}
	return window
}

func fetchQuota(s store, client *http.Client, refresh func(store, login) (login, error)) (quotaStatus, error) {
	data, err := readAuth(s.active)
	if err != nil {
		return quotaStatus{}, err
	}
	account, err := parseLogin(data)
	if err != nil {
		return quotaStatus{}, err
	}
	return quotaForLogin(account, client, func(account login) (login, error) {
		return refresh(s, account)
	})
}

func quotaForLogin(account login, client *http.Client, refresh func(login) (login, error)) (quotaStatus, error) {
	var err error
	renewed := !account.expiry.IsZero() && !account.expiry.After(time.Now().Add(time.Minute))
	if renewed {
		account, err = refresh(account)
		if err != nil {
			return quotaStatus{}, err
		}
	}
	result, err := requestUsage(client, account)
	if err != httpStatus(401) || renewed {
		return result, err
	}
	account, err = refresh(account)
	if err != nil {
		return quotaStatus{}, err
	}
	return requestUsage(client, account)
}

func renew(s store, account login) (login, error) {
	return renewAt(s, s.active, account)
}

func renewAt(s store, path string, account login) (login, error) {
	directory, err := os.MkdirTemp("", "codex-usage-")
	if err != nil {
		return login{}, err
	}
	defer os.RemoveAll(directory)
	staged := filepath.Join(directory, "auth.json")
	if err := writeAuth(staged, account.data, nil); err != nil {
		return login{}, err
	}
	if err := runCodexRefresh(directory); err != nil {
		return login{}, err
	}
	data, err := readAuth(staged)
	if err != nil {
		return login{}, err
	}
	updated, err := parseLogin(data)
	if err != nil {
		return login{}, err
	}
	if !account.matches(updated) {
		return login{}, errors.New("renewed login belongs to a different account")
	}
	if updated.token == account.token || (!updated.expiry.IsZero() && !updated.expiry.After(time.Now())) {
		return login{}, errors.New("Codex did not return a refreshed access token; run codex login again")
	}
	if path == s.active {
		if _, err := s.archive(updated); err != nil {
			return login{}, err
		}
	}
	if err := writeAuth(path, updated.data, account.data); err != nil {
		return login{}, err
	}
	return updated, nil
}

func runCodexRefresh(directory string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := runCodexRefreshAt(ctx, "codex", directory); err != nil {
		return errors.New("Codex could not renew this login; run codex login again")
	}
	return nil
}

var errAuthRequired = errors.New("authorization required")
var errAuthUnavailable = errors.New("authentication unavailable")

func runCodexRefreshAt(ctx context.Context, executable, directory string) error {
	command := exec.CommandContext(ctx, executable, "-c", `cli_auth_credentials_store="file"`, "app-server", "--listen", "stdio://")
	command.Dir = directory
	command.Env = codexCommandEnv(executable, directory)
	input, err := command.StdinPipe()
	if err != nil {
		return errAuthUnavailable
	}
	defer input.Close()
	output, err := command.StdoutPipe()
	if err != nil {
		return errAuthUnavailable
	}
	defer output.Close()
	stopClosing := context.AfterFunc(ctx, func() {
		_ = input.Close()
		_ = output.Close()
	})
	defer stopClosing()
	if err := command.Start(); err != nil {
		return errAuthUnavailable
	}
	defer func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	}()
	if err := refreshProtocol(input, output); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errAuthRequired) {
			return errAuthRequired
		}
		return errAuthUnavailable
	}
	return nil
}

func refreshProtocol(input io.Writer, output io.Reader) error {
	encoder := json.NewEncoder(input)
	if err := encoder.Encode(map[string]any{
		"id": 1, "method": "initialize",
		"params": map[string]any{"clientInfo": map[string]string{"name": "codex_usage", "version": "1.0.0"}},
	}); err != nil {
		return err
	}
	expected := 1
	scanner := bufio.NewScanner(output)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var message struct {
			ID     json.RawMessage
			Error  json.RawMessage
			Result *struct {
				Account struct{ Type string }
			}
		}
		if len(scanner.Bytes()) == 0 {
			continue
		}
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			return err
		}
		if string(message.ID) != strconv.Itoa(expected) {
			continue
		}
		if len(message.Error) > 0 && string(message.Error) != "null" {
			var rpcError struct{ Message string }
			_ = json.Unmarshal(message.Error, &rpcError)
			detail := strings.ToLower(rpcError.Message)
			for _, marker := range []string{
				"refresh_token_expired", "refresh_token_reused", "refresh_token_invalidated",
				"refresh token has expired", "refresh token has already been used",
				"refresh token has been revoked", "not authenticated", "unauthorized",
			} {
				if strings.Contains(detail, marker) {
					return errAuthRequired
				}
			}
			return errAuthUnavailable
		}
		if message.Result == nil {
			break
		}
		if expected == 2 {
			if message.Result.Account.Type == "chatgpt" {
				return nil
			}
			return errAuthRequired
		}
		if err := encoder.Encode(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
			return err
		}
		if err := encoder.Encode(map[string]any{"id": 2, "method": "account/read", "params": map[string]bool{"refreshToken": true}}); err != nil {
			return err
		}
		expected = 2
	}
	return errors.New("incomplete Codex refresh")
}
