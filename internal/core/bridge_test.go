package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBridgeReadOnlyUsageContract(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "Bearer synthetic-secret" ||
			req.Header.Get("ChatGPT-Account-Id") != "fixture-workspace" {
			return nil, fmt.Errorf("unexpected credentials")
		}
		var body string
		switch req.URL.Path {
		case "/backend-api/wham/usage":
			body = `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":"25","reset_at":1800000000000}},"credits":{"balance":"12.5"}}`
		case "/backend-api/wham/rate-limit-reset-credits":
			body = `{"available_count":"2","credits":[{"status":"available","expires_at":"2027-02-01T00:00:00Z"},{"status":"available","expires_at":"2027-01-01T00:00:00Z"}]}`
		case "/backend-api/subscriptions":
			if req.URL.Query().Get("account_id") != "fixture-workspace" {
				return nil, fmt.Errorf("incorrect workspace")
			}
			body = `{"active_until":"2027-03-01T00:00:00.123Z"}`
		default:
			return nil, fmt.Errorf("unknown endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for _, test := range []struct {
		operation string
		want      []string
	}{
		{"usage", []string{`"planType":"pro"`, `"remainingPercent":75`, `"credits":12.5`}},
		{"resetCredits", []string{`"availableCount":2`, `"nextExpiry":"2027-01-01T00:00:00Z"`}},
		{"subscriptionExpiry", []string{`"result":"2027-03-01T00:00:00.123Z"`}},
	} {
		var out bytes.Buffer
		input := fmt.Sprintf(`{"operation":%q,"accessToken":"synthetic-secret","accountID":"fixture-workspace"}`, test.operation)
		if err := runBridge(strings.NewReader(input), &out, client); err != nil {
			t.Fatal(err)
		}
		for _, want := range test.want {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("%s: %s", test.operation, out.String())
			}
		}
		if strings.Contains(out.String(), "synthetic-secret") {
			t.Fatal("credential exposed")
		}
	}
}

func TestBridgeErrorsAndNoUnsafeURL(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("server-secret"))}, nil
	})}
	var out bytes.Buffer
	if err := runBridge(strings.NewReader(`{"operation":"usage","accessToken":"fixture"}`), &out, client); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"status":401`) || strings.Contains(out.String(), "server-secret") {
		t.Fatalf("invalid error: %s", out.String())
	}
	if err := runBridge(strings.NewReader(`{"operation":"usage","accessToken":"fixture","baseURL":"http://insecure.example.test"}`), &out, client); err == nil || calls != 1 {
		t.Fatal("unsafe URL was used")
	}
}

func TestBridgeAntigravityDecodeIsOffline(t *testing.T) {
	data := []byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.75,"reset_time":"invalid"}]}]}}}`)
	request, err := json.Marshal(bridgeRequest{Operation: "antigravityUsage", Payload: data})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected network request")
		return nil, fmt.Errorf("network not expected")
	})}
	if err := runBridge(bytes.NewReader(request), &out, client); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"remainingPercent":75`) || strings.Contains(out.String(), "invalid") {
		t.Fatalf("unexpected offline output: %s", out.String())
	}
}
