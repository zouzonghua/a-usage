package core

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The bundled macOS helper reads a single request from stdin. Tokens are
// deliberately excluded from arguments, environment variables and output.
// Read-only usage and staged authentication never write the active account store.
type bridgeRequest struct {
	Operation     string `json:"operation"`
	Token         string `json:"accessToken"`
	AccountID     string `json:"accountID"`
	BaseURL       string `json:"baseURL"`
	Payload       []byte `json:"payload,omitempty"`
	StagingHome   string `json:"stagingHome,omitempty"`
	Executable    string `json:"executable,omitempty"`
	TimeoutMillis int64  `json:"timeoutMillis,omitempty"`
	ProfileID     string `json:"profileID,omitempty"`
}

type bridgeError struct {
	Kind   string `json:"kind"`
	Status int    `json:"status,omitempty"`
}

type bridgeResponse struct {
	Result any          `json:"result,omitempty"`
	Error  *bridgeError `json:"error,omitempty"`
}

type bridgeUsage struct {
	PlanType  string       `json:"planType,omitempty"`
	Primary   *quotaWindow `json:"primary,omitempty"`
	Secondary *quotaWindow `json:"secondary,omitempty"`
	Credits   *float64     `json:"credits,omitempty"`
}

func runBridge(in io.Reader, out io.Writer, client *http.Client) error {
	const maxRequest = 2 << 20
	data, err := io.ReadAll(io.LimitReader(in, maxRequest+1))
	if err != nil || len(data) > maxRequest {
		return errors.New("invalid bridge request")
	}
	var request bridgeRequest
	if json.Unmarshal(data, &request) != nil {
		return errors.New("invalid bridge request")
	}
	if request.Operation == "accountInventory" {
		s, err := newStore()
		if err != nil {
			return writeAuthBridgeFailure(out, "invalidAuth")
		}
		return json.NewEncoder(out).Encode(bridgeResponse{Result: inspectAccountInventory(s, newAntigravityStore(s))})
	}
	if request.Operation == "accountSwitch" || request.Operation == "accountImport" || request.Operation == "accountReplace" || request.Operation == "agyImport" || request.Operation == "agySwitch" || request.Operation == "accountRemove" || request.Operation == "agyRemove" {
		return runAccountBridge(request, out)
	}
	if request.Operation == "authRefresh" || request.Operation == "authLogin" {
		return runAuthBridge(request, out)
	}
	if request.Operation == "agyStatus" {
		return runAGYBridge(request, out)
	}
	if request.Operation == "antigravityUsage" {
		status, err := parseAntigravityUsage(request.Payload)
		if err != nil {
			return writeBridgeError(out, err)
		}
		// Swift models accept nil for invalid or missing reset dates.
		for i := range status.Windows {
			reset, err := time.Parse(time.RFC3339Nano, status.Windows[i].ResetAt)
			if err != nil || reset.Unix() <= 0 {
				status.Windows[i].ResetAt = ""
			}
		}
		return json.NewEncoder(out).Encode(bridgeResponse{Result: status})
	}
	if strings.TrimSpace(request.Token) == "" {
		return errors.New("invalid bridge request")
	}
	base := strings.TrimRight(request.BaseURL, "/")
	if base == "" {
		base = usageBaseURL
	}
	target, err := url.Parse(base)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" ||
		target.User != nil || target.RawQuery != "" || target.Fragment != "" {
		return errors.New("invalid quota service URL")
	}
	account := login{token: request.Token, workspace: request.AccountID}
	var result any
	switch request.Operation {
	case "usage":
		quota, err := requestUsageAt(client, account, base)
		if err != nil {
			return writeBridgeError(out, err)
		}
		result = bridgeUsage{quota.plan, quota.Primary, quota.Secondary, quota.credits}
	case "resetCredits", "subscriptionExpiry":
		details := *client
		if details.Timeout == 0 || details.Timeout > 8*time.Second {
			details.Timeout = 8 * time.Second
		}
		if request.Operation == "resetCredits" {
			result, err = resetCreditsAt(&details, account, base)
		} else {
			result, err = subscriptionExpiryAt(&details, account, base)
		}
		if err != nil {
			return writeBridgeError(out, err)
		}
	default:
		return errors.New("invalid bridge operation")
	}
	return json.NewEncoder(out).Encode(bridgeResponse{Result: result})
}

func writeBridgeError(out io.Writer, err error) error {
	var status httpStatus
	if errors.As(err, &status) {
		return json.NewEncoder(out).Encode(bridgeResponse{Error: &bridgeError{Kind: "http", Status: int(status)}})
	}
	// Do not serialize arbitrary errors or server responses.
	kind := "invalidResponse"
	switch err.Error() {
	case "could not reach the quota service":
		kind = "network"
	case "Antigravity not logged in; run agy login first":
		kind = "unauthorized"
	}
	return json.NewEncoder(out).Encode(bridgeResponse{Error: &bridgeError{Kind: kind}})
}
