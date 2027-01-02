package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/google/go-github/v84/github"
)

const githubTokenEnv = "GH_TOKEN"

func githubJobs(client *github.Client, configJobs []job) ([]sourceJob, error) {
	token := strings.TrimSpace(os.Getenv(githubTokenEnv))
	if token == "" {
		return nil, fmt.Errorf("%s is required", githubTokenEnv)
	}
	// One adapter client shares secondary rate-limit cooldowns across both APIs.
	shared := &searcher{client: client.WithAuthToken(token)}
	jobs := make([]sourceJob, 0, len(configJobs))
	for _, cfg := range configJobs {
		job := sourceJob{executable: cfg.executable}
		if cfg.graphql != nil {
			job.source = githubGraphQLSource{client: shared, config: *cfg.graphql}
			job.prepare = graphQLInput(cfg.literalArgs)
		} else {
			job.source = githubSearchSource{client: shared, query: cfg.query}
			job.prepare = searchInput(cfg.arguments)
		}
		if cfg.eventJSON {
			job.prepare = eventJSONInput(cfg.literalArgs)
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}
