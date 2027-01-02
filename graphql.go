package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
)

type githubGraphQLSource struct {
	client *searcher
	config graphQLSource
}

func (s githubGraphQLSource) Receive(ctx context.Context, _ func(string)) ([]Delivery, error) {
	nodes, err := s.client.graphQLNodes(ctx, s.config)
	if err != nil {
		return nil, fmt.Errorf("graphql: %w", err)
	}
	deliveries := make([]Delivery, 0, len(nodes))
	for i, node := range nodes {
		deliveries = append(deliveries, Delivery{
			Event: graphQLEvent(node), Label: fmt.Sprintf("node %d", i+1),
		})
	}
	return deliveries, nil
}

func graphQLEvent(node json.RawMessage) Event {
	event := Event{Source: "github.graphql", Type: "node", Payload: node}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(node, &fields) // graphQLNodes has already checked the node is an object.
	if kind := jsonString(fields["__typename"]); kind != "" {
		event.Type = kind
	}
	if id := jsonString(fields["id"]); id != "" {
		event.ID = &id
	}
	var repo map[string]json.RawMessage
	if json.Unmarshal(fields["repository"], &repo) == nil {
		for field, key := range map[string]string{"id": "repository_id", "nameWithOwner": "repository_name", "url": "repository_url"} {
			if value := jsonString(repo[field]); value != "" {
				if event.Scope == nil {
					event.Scope = make(map[string]string)
				}
				event.Scope[key] = value
			}
		}
	}
	return event
}

func jsonString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

func graphQLInput(args []string) func(Event) ([]string, io.Reader, error) {
	return func(event Event) ([]string, io.Reader, error) {
		return args, bytes.NewReader(event.Payload), nil
	}
}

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
