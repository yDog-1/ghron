package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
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

func (s *searcher) issues(ctx context.Context, query string, warn func(string)) ([]*github.Issue, error) {
	var issues []*github.Issue
	warnedTotal, warnedIncomplete := false, false
	opts := &github.SearchOptions{ListOptions: github.ListOptions{PerPage: 100}}
	for {
		if err := s.wait(ctx, s.searchCooldown); err != nil {
			return issues, err
		}
		result, resp, err := s.client.Search.Issues(ctx, query, opts)
		s.recordCooldown(resp, err, &s.searchCooldown)
		if err != nil {
			return issues, err
		}
		if !warnedTotal && result.GetTotal() > 1000 {
			warnedTotal = true
			if warn != nil {
				warn("search has more than 1000 results; results are limited to 1000")
			}
		}
		if !warnedIncomplete && result.GetIncompleteResults() {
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
		opts.Page = resp.NextPage
	}
}
