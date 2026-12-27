package core

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const statusConcurrency = 4

// A single gate covers both providers and supplemental requests. Credential
// renewal is serialized independently of read-only quota queries.
type statusQueries struct {
	slots         chan struct{}
	renew         sync.Mutex
	codexProgress func(string, codexStatusResult)
	agyProgress   func(string, antigravityStatusResult)
}

func newStatusQueries() *statusQueries {
	return &statusQueries{slots: make(chan struct{}, statusConcurrency)}
}

func (q *statusQueries) acquire() func() {
	q.slots <- struct{}{}
	return func() { <-q.slots }
}

// Workers may finish out of order; only the caller writes output, in the
// original account order. Use a bounded pool regardless of account count.
func orderedStatusResults[A, R any](accounts []A, query func(A) R) []chan R {
	results := make([]chan R, len(accounts))
	jobs := make(chan int, len(accounts))
	for i := range accounts {
		results[i] = make(chan R, 1)
		jobs <- i
	}
	close(jobs)
	for range min(len(accounts), statusConcurrency) {
		go func() {
			for i := range jobs {
				results[i] <- query(accounts[i])
			}
		}()
	}
	return results
}

type codexStatusResult struct {
	quota                                      quotaStatus
	resets                                     string
	subscription                               time.Time
	err                                        error
	quotaReady, resetsReady, subscriptionReady bool
}

func (q *statusQueries) codex(s store, account savedLogin, client *http.Client) codexStatusResult {
	path := s.profilePath(account.id)
	if account.id == "system" {
		path = s.active
	}
	credentials := account.login
	release := q.acquire()
	quota, err := quotaForLogin(credentials, client, func(account login) (login, error) {
		q.renew.Lock()
		defer q.renew.Unlock()
		updated, err := renewAt(s, path, account)
		if err == nil {
			credentials = updated
		}
		return updated, err
	})
	release()
	publish := func(result codexStatusResult) {
		if q.codexProgress != nil {
			q.codexProgress(account.id, result)
		}
	}
	if err != nil {
		result := codexStatusResult{err: err}
		publish(result)
		return result
	}

	detailsClient := *client
	if detailsClient.Timeout == 0 || detailsClient.Timeout > 8*time.Second {
		detailsClient.Timeout = 8 * time.Second
	}
	result := codexStatusResult{quota: quota, quotaReady: true}
	publish(result)
	resets := make(chan string, 1)
	subscription := make(chan time.Time, 1)
	go func() {
		release := q.acquire()
		defer release()
		value := "unavailable"
		if count, err := resetCount(&detailsClient, credentials); err == nil {
			value = strconv.Itoa(count)
		}
		resets <- value
	}()
	go func() {
		release := q.acquire()
		defer release()
		subscription <- subscriptionExpiry(&detailsClient, credentials)
	}()
	for !result.resetsReady || !result.subscriptionReady {
		select {
		case result.resets = <-resets:
			result.resetsReady = true
		case result.subscription = <-subscription:
			result.subscriptionReady = true
		}
		publish(result)
	}
	return result
}

func printAllStatuses(output io.Writer, s store, client *http.Client) error {
	accounts, err := s.listedAccounts()
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		_, err := parseLogin(nil)
		return err
	}
	return withStatusProgress(output, accounts, nil, false, func(out io.Writer, q *statusQueries) error {
		return printCodexStatuses(out, s, accounts, client, q)
	})
}

func printCodexStatuses(output io.Writer, s store, accounts []savedLogin, client *http.Client, q *statusQueries) error {
	results := orderedStatusResults(accounts, func(account savedLogin) codexStatusResult {
		return q.codex(s, account, client)
	})
	failed := 0
	for index, account := range accounts {
		if index > 0 {
			fmt.Fprintln(output)
		}
		result := <-results[index]
		printCodexStatusEntry(output, account, result, "")
		if result.err != nil {
			failed++
		}
	}
	if failed != 0 {
		return fmt.Errorf("quota unavailable for %d of %d accounts", failed, len(accounts))
	}
	return nil
}

func printCodexStatusEntry(output io.Writer, account savedLogin, result codexStatusResult, loading string) {
	fmt.Fprintf(output, "%s %s (%s)\n", accountMarker(account.id), account.label(account.id), account.id)
	if result.err != nil {
		fmt.Fprintf(output, "  Quota unavailable: %v\n", result.err)
		return
	}
	plan, resets, expiry := loading, loading, loading
	if result.quotaReady {
		plan = first(result.quota.plan, "unavailable")
	}
	if result.resetsReady {
		resets = result.resets
	}
	if result.subscriptionReady {
		expiry = localStatusTime(result.subscription)
	}
	fmt.Fprintf(output, "  Plan: %s\n  Reset credits: %s\n  Subscription expires: %s\n", plan, resets, expiry)
	if result.quotaReady {
		printWindow(output, "  5-hour", result.quota.Primary)
		printWindow(output, "  Weekly", result.quota.Secondary)
	} else {
		fmt.Fprintf(output, "  5-hour: %s\n  Weekly: %s\n", loading, loading)
	}
}

type antigravityStatusResult struct {
	status antigravityStatus
	err    error
}

func (q *statusQueries) antigravity(a antigravityStore, account savedAntigravityLogin) antigravityStatusResult {
	release := q.acquire()
	defer release()
	status, err := fetchAntigravityStatusForAccount(a, account)
	return antigravityStatusResult{status, err}
}

func printAntigravityStatuses(output io.Writer, a antigravityStore) error {
	accounts, err := a.listedAccounts()
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		_, err := parseAntigravityLogin(nil)
		return err
	}
	return withStatusProgress(output, nil, accounts, false, func(out io.Writer, q *statusQueries) error {
		return printAntigravityAccountStatuses(out, a, accounts, q)
	})
}

func printAntigravityAccountStatuses(output io.Writer, a antigravityStore, accounts []savedAntigravityLogin, q *statusQueries) error {
	failed := 0
	printResult := func(index int, account savedAntigravityLogin, result antigravityStatusResult) {
		if index > 0 {
			fmt.Fprintln(output)
		}
		printAGYStatusEntry(output, account, &result, "")
		if q.agyProgress != nil {
			q.agyProgress(account.id, result)
		}
		if result.err != nil {
			failed++
		}
	}

	// The fast path snapshots existing companion files before the active
	// process starts. Each saved account still runs in its own private home.
	// On a cold/missing session, retain the active-first initialization path.
	start := 0
	snapshot := a.querySnapshot()
	parallel := len(accounts) > 1 && accounts[0].id == "system" &&
		snapshot.complete && len(snapshot.files) > 0
	var activeDone chan antigravityStatusResult
	if len(accounts) > 0 && accounts[0].id == "system" {
		start = 1
		if parallel {
			activeDone = make(chan antigravityStatusResult, 1)
			go func() { activeDone <- q.antigravity(a, accounts[0]) }()
		} else {
			printResult(0, accounts[0], q.antigravity(a, accounts[0]))
			snapshot = a.querySnapshot()
		}
	}
	saved := accounts[start:]
	results := orderedStatusResults(saved, func(account savedAntigravityLogin) antigravityStatusResult {
		release := q.acquire()
		defer release()
		status, err := fetchAntigravityStatusWithSnapshot(a, account, snapshot, fetchAntigravityStatus)
		result := antigravityStatusResult{status, err}
		if err == nil && q.agyProgress != nil {
			q.agyProgress(account.id, result)
		}
		return result
	})
	var updated agyQuerySnapshot
	if parallel {
		printResult(0, accounts[0], <-activeDone)
		updated = a.querySnapshot()
	}
	for i, account := range saved {
		result := <-results[i]
		// Retry only a failed speculative query when the active process
		// actually refreshed companion files. Never retry with changed
		// saved credentials (including a concurrent external update).
		if parallel && result.err != nil && updated.complete && snapshot.changed(updated) {
			if data, err := readAuth(a.profileTokenPath(account.id)); err == nil && bytes.Equal(data, account.tokenData) {
				result = q.antigravity(a, account)
			}
		}
		printResult(i+start, account, result)
	}
	if failed != 0 {
		return fmt.Errorf("quota unavailable for %d of %d Antigravity accounts", failed, len(accounts))
	}
	return nil
}

func printAGYStatusEntry(output io.Writer, account savedAntigravityLogin, result *antigravityStatusResult, loading string) {
	fmt.Fprintf(output, "%s %s (%s)\n", accountMarker(account.id), account.label(account.id), account.id)
	if result == nil {
		fmt.Fprintf(output, "  Quota: %s\n", loading)
		return
	}
	if result.err != nil {
		fmt.Fprintf(output, "  Quota unavailable: %v\n", result.err)
		return
	}
	now := time.Now()
	for _, w := range result.status.Windows {
		printQuotaLine(output, "  "+w.Label, w.Remaining, w.ResetAt, now)
	}
}

func printAllProviderStatuses(output io.Writer, s store, client *http.Client) error {
	accounts, codexErr := s.listedAccounts()
	a := newAntigravityStore(s)
	agyAccounts, agyErr := a.listedAccounts()
	if len(accounts) == 0 && len(agyAccounts) == 0 {
		if err := errors.Join(codexErr, agyErr); err != nil {
			return err
		}
		_, err := parseLogin(nil)
		return err
	}

	return withStatusProgress(output, accounts, agyAccounts, true, func(out io.Writer, q *statusQueries) error {
		return printProviderStatuses(out, s, a, accounts, agyAccounts, codexErr, agyErr, client, q)
	})
}

func printProviderStatuses(output io.Writer, s store, a antigravityStore, accounts []savedLogin, agyAccounts []savedAntigravityLogin, codexErr, agyErr error, client *http.Client, q *statusQueries) error {
	if len(accounts) == 0 {
		printSectionHeader(output, "Antigravity")
		return errors.Join(codexErr, printAntigravityAccountStatuses(newIndentWriter(output, "  "), a, agyAccounts, q))
	}
	// Codex is rendered immediately in its existing order; AGY is queried
	// concurrently into a separate buffer, then printed as its own section.
	var agyOutput bytes.Buffer
	agyDone := make(chan error, 1)
	if len(agyAccounts) > 0 {
		go func() {
			agyDone <- printAntigravityAccountStatuses(newIndentWriter(&agyOutput, "  "), a, agyAccounts, q)
		}()
	}
	printSectionHeader(output, "Codex")
	codexErr = printCodexStatuses(newIndentWriter(output, "  "), s, accounts, client, q)
	if len(agyAccounts) > 0 {
		agyErr = <-agyDone
		fmt.Fprintln(output)
		printSectionHeader(output, "Antigravity")
		_, _ = io.Copy(output, &agyOutput)
	}
	return errors.Join(codexErr, agyErr)
}
