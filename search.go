package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/google/go-github/v84/github"
)

type searcher struct {
	client            *github.Client
	searchCooldown    time.Time
	graphQLCooldown   time.Time
	secondaryCooldown time.Time
}

func (s *searcher) wait(ctx context.Context, primary time.Time) error {
	until := primary
	if s.secondaryCooldown.After(until) {
		until = s.secondaryCooldown
	}
	if delay := time.Until(until); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (s *searcher) recordCooldown(resp *github.Response, err error, cooldown *time.Time) {
	var until time.Time
	if resp != nil && resp.Response != nil && resp.Header.Get("X-RateLimit-Remaining") == "0" {
		until = resp.Rate.Reset.Time
	}
	var primary *github.RateLimitError
	primaryLimited := errors.As(err, &primary)
	if primaryLimited && primary.Rate.Reset.Time.After(until) {
		until = primary.Rate.Reset.Time
	}
	var secondary *github.AbuseRateLimitError
	var apiErr *github.ErrorResponse
	if resp != nil && resp.Response != nil {
		if errors.As(err, &secondary) || resp.StatusCode == http.StatusTooManyRequests ||
			(resp.StatusCode == http.StatusForbidden && errors.As(err, &apiErr) && isSecondaryLimit(apiErr.Message)) {
			recordRetryAfter(resp, &s.secondaryCooldown)
		} else if primaryLimited {
			recordRetryAfter(resp, &until)
		}
	}
	if until.After(*cooldown) {
		*cooldown = until
	}
}

func isSecondaryLimit(message string) bool {
	return strings.Contains(strings.ToLower(message), "secondary rate limit")
}

func recordRetryAfter(resp *github.Response, until *time.Time) {
	retry, err := time.ParseDuration(resp.Header.Get("Retry-After") + "s")
	now := time.Now()
	if err == nil && retry >= 0 {
		if retryAt := now.Add(retry); retryAt.After(*until) {
			*until = retryAt
		}
	} else if !until.After(now) {
		*until = now.Add(time.Minute)
	}
}

type searchIssue struct {
	*github.Issue
	payload json.RawMessage
}

func (i *searchIssue) UnmarshalJSON(data []byte) error {
	i.payload = append(i.payload[:0], data...)
	return json.Unmarshal(data, &i.Issue)
}

// Keep the original item JSON, including fields not modeled by go-github,
// while using its client for authentication, response pagination and errors.
func (s *searcher) searchPage(ctx context.Context, query string, page int) (result struct {
	Total      int           `json:"total_count"`
	Incomplete bool          `json:"incomplete_results"`
	Issues     []searchIssue `json:"items"`
}, resp *github.Response, err error) {
	params := url.Values{"q": {query}, "per_page": {"100"}}
	if page != 0 {
		params.Set("page", strconv.Itoa(page))
	}
	req, err := s.client.NewRequest(http.MethodGet, "search/issues?"+params.Encode(), nil)
	if err != nil {
		return result, nil, err
	}
	// Match go-github's Search.Issues media type.
	req.Header.Set("Accept", "application/vnd.github.squirrel-girl-preview")
	resp, err = s.client.Do(ctx, req, &result)
	return result, resp, err
}

func (s *searcher) issues(ctx context.Context, query string, warn func(string)) ([]searchIssue, error) {
	var issues []searchIssue
	warnedTotal, warnedIncomplete := false, false
	page := 0
	for {
		if err := s.wait(ctx, s.searchCooldown); err != nil {
			return issues, err
		}
		result, resp, err := s.searchPage(ctx, query, page)
		s.recordCooldown(resp, err, &s.searchCooldown)
		if err != nil {
			return issues, err
		}
		if !warnedTotal && result.Total > 1000 {
			warnedTotal = true
			if warn != nil {
				warn("search has more than 1000 results; results are limited to 1000")
			}
		}
		if !warnedIncomplete && result.Incomplete {
			warnedIncomplete = true
			if warn != nil {
				warn("search results are incomplete")
			}
		}
		remaining := 1000 - len(issues)
		if len(result.Issues) > remaining {
			issues = append(issues, result.Issues[:remaining]...)
		} else {
			issues = append(issues, result.Issues...)
		}
		if len(issues) >= 1000 || resp == nil || resp.NextPage == 0 {
			return issues, nil
		}
		page = resp.NextPage
	}
}

type githubSearchSource struct {
	client *searcher
	query  string
}

func (s githubSearchSource) Receive(ctx context.Context, warn func(string)) ([]Delivery, error) {
	issues, err := s.client.issues(ctx, s.query, warn)
	if err != nil {
		err = fmt.Errorf("search: %w", err)
	}
	deliveries := make([]Delivery, 0, len(issues))
	for _, issue := range issues {
		event := Event{Source: "github.search", Type: "Issue", Payload: issue.payload}
		if issue.GetPullRequestLinks() != nil {
			event.Type = "PullRequest"
		}
		if id := issue.GetNodeID(); id != "" {
			event.ID = &id
		} else if id := issue.GetID(); id != 0 {
			value := strconv.FormatInt(id, 10)
			event.ID = &value
		}
		if repo := issue.GetRepositoryURL(); repo != "" {
			event.Scope = map[string]string{"repository_url": repo}
		}
		deliveries = append(deliveries, Delivery{Event: event, Label: fmt.Sprintf("result #%d", issue.GetNumber())})
	}
	return deliveries, err
}

func searchInput(templates []*template.Template) func(Event) ([]string, io.Reader, error) {
	return func(event Event) ([]string, io.Reader, error) {
		var issue *github.Issue
		if err := json.Unmarshal(event.Payload, &issue); err != nil {
			return nil, nil, fmt.Errorf("decode search result: %w", err)
		}
		args := make([]string, 0, len(templates))
		for i, arg := range templates {
			var value strings.Builder
			if err := arg.Execute(&value, issue); err != nil {
				return nil, nil, fmt.Errorf("render command argument %d: %w", i+1, err)
			}
			if strings.ContainsRune(value.String(), 0) {
				return nil, nil, fmt.Errorf("render command argument %d: contains NUL", i+1)
			}
			args = append(args, value.String())
		}
		return args, nil, nil
	}
}
