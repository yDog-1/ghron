package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
)

type graphQLSource struct {
	query          string
	connection     []string
	cursorVariable string
	variables      map[string]any
}

// graphQLNodes fetches the selected connection without exposing partial results.
func (s *searcher) graphQLNodes(ctx context.Context, source graphQLSource) ([]json.RawMessage, error) {
	var nodes []json.RawMessage
	seen := make(map[string]bool)
	variables := make(map[string]any, len(source.variables)+1)
	maps.Copy(variables, source.variables)
	variables[source.cursorVariable] = nil
	for {
		if err := s.wait(ctx, s.graphQLCooldown); err != nil {
			return nil, err
		}
		req, err := s.client.NewRequest(http.MethodPost, "graphql", struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}{source.query, variables})
		if err != nil {
			return nil, err
		}
		var body bytes.Buffer
		resp, err := s.client.Do(ctx, req, &body)
		s.recordCooldown(resp, err, &s.graphQLCooldown)
		if err != nil {
			return nil, err
		}
		var envelope struct {
			Data   json.RawMessage `json:"data"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(body.Bytes(), &envelope); err != nil {
			return nil, fmt.Errorf("decode GraphQL response: %w", err)
		}
		if len(envelope.Errors) > 0 {
			messages := make([]string, 0, len(envelope.Errors))
			for _, apiErr := range envelope.Errors {
				if isSecondaryLimit(apiErr.Message) {
					recordRetryAfter(resp, &s.secondaryCooldown)
				}
				messages = append(messages, apiErr.Message)
			}
			return nil, fmt.Errorf("GraphQL errors: %s", strings.Join(messages, "; "))
		}
		selected := envelope.Data
		for _, key := range source.connection {
			var object map[string]json.RawMessage
			if err := json.Unmarshal(selected, &object); err != nil || len(object[key]) == 0 {
				return nil, fmt.Errorf("invalid GraphQL connection path at %q", key)
			}
			selected = object[key]
		}
		var connection struct {
			Nodes    []json.RawMessage `json:"nodes"`
			PageInfo struct {
				HasNextPage *bool           `json:"hasNextPage"`
				EndCursor   json.RawMessage `json:"endCursor"`
			} `json:"pageInfo"`
		}
		if err := json.Unmarshal(selected, &connection); err != nil {
			return nil, fmt.Errorf("invalid GraphQL connection: %w", err)
		}
		if connection.Nodes == nil {
			return nil, fmt.Errorf("missing GraphQL connection or nodes")
		}
		for _, node := range connection.Nodes {
			if node[0] != '{' {
				return nil, fmt.Errorf("invalid GraphQL node: expected object")
			}
		}
		pageInfo := connection.PageInfo
		if pageInfo.HasNextPage == nil || len(pageInfo.EndCursor) == 0 {
			return nil, fmt.Errorf("invalid GraphQL pageInfo: expected hasNextPage and endCursor")
		}
		var endCursor *string
		if err := json.Unmarshal(pageInfo.EndCursor, &endCursor); err != nil {
			return nil, fmt.Errorf("invalid GraphQL endCursor: %w", err)
		}
		nodes = append(nodes, connection.Nodes...)
		if !*pageInfo.HasNextPage {
			return nodes, nil
		}
		if endCursor == nil || *endCursor == "" || seen[*endCursor] {
			return nil, fmt.Errorf("missing or repeated GraphQL cursor")
		}
		variables[source.cursorVariable] = *endCursor
		seen[*endCursor] = true
	}
}
