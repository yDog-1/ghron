package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

type graphQLConfig struct {
	QueryFile      string         `toml:"query_file"`
	Connection     string         `toml:"connection"`
	CursorVariable *string        `toml:"cursor_variable"`
	Variables      map[string]any `toml:"variables"`
}

var graphQLName = regexp.MustCompile(`^[_A-Za-z][_0-9A-Za-z]*$`)

func (c graphQLConfig) load(configDir string) (graphQLSource, error) {
	if strings.TrimSpace(c.QueryFile) == "" {
		return graphQLSource{}, fmt.Errorf("query_file must not be blank")
	}
	connection := strings.Split(c.Connection, ".")
	for _, name := range connection {
		if !graphQLName.MatchString(name) {
			return graphQLSource{}, fmt.Errorf("connection must be a dot-separated path of GraphQL response keys")
		}
	}
	cursor := "cursor"
	if c.CursorVariable != nil {
		cursor = *c.CursorVariable
	}
	if !graphQLName.MatchString(cursor) {
		return graphQLSource{}, fmt.Errorf("cursor_variable must be a GraphQL variable name without $")
	}
	if _, ok := c.Variables[cursor]; ok {
		return graphQLSource{}, fmt.Errorf("variable %q is reserved for pagination", cursor)
	}
	for name, value := range c.Variables {
		if !graphQLName.MatchString(name) {
			return graphQLSource{}, fmt.Errorf("invalid GraphQL variable name %q", name)
		}
		if !isJSONValue(value) {
			return graphQLSource{}, fmt.Errorf("variable %q must use JSON-compatible values, not TOML dates or times", name)
		}
		if _, err := json.Marshal(value); err != nil {
			return graphQLSource{}, fmt.Errorf("invalid JSON for variable %q: %w", name, err)
		}
	}

	path := c.QueryFile
	if !filepath.IsAbs(path) {
		path = filepath.Join(configDir, path)
	}
	query, err := os.ReadFile(path)
	if err != nil {
		return graphQLSource{}, fmt.Errorf("read query_file: %w", err)
	}
	doc, err := parser.ParseQuery(&ast.Source{Name: path, Input: string(query)})
	if err != nil {
		return graphQLSource{}, fmt.Errorf("parse query_file: %w", err)
	}
	if len(doc.Operations) != 1 || doc.Operations[0].Operation != ast.Query {
		return graphQLSource{}, fmt.Errorf("query_file must contain exactly one query operation, not a mutation or subscription")
	}
	def := doc.Operations[0].VariableDefinitions.ForName(cursor)
	if def == nil || def.Type.String() != "String" || def.DefaultValue != nil {
		return graphQLSource{}, fmt.Errorf("query must declare $%s as a nullable String without a default", cursor)
	}
	return graphQLSource{query: string(query), connection: connection, cursorVariable: cursor, variables: c.Variables}, nil
}

func isJSONValue(value any) bool {
	switch value := value.(type) {
	case string, bool, int64, float64:
		return true
	case []any:
		for _, element := range value {
			if !isJSONValue(element) {
				return false
			}
		}
		return true
	case map[string]any:
		for _, element := range value {
			if !isJSONValue(element) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
