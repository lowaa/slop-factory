package agy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lowaa/slop-factory/slop-bot/internal/harness/registry"
)

// probe is doctor's check of agy: the model list proves the sign-in, and
// the terms caveat is given once.
func probe(ctx context.Context, p registry.Prober) {
	ids, err := models(ctx, p)
	if err != nil {
		p.Fail("signed in", "agy couldn't list its models (not signed in?): "+err.Error(),
			"run agy and sign in, or give it a Gemini API key (see the terms warning)")
	} else {
		p.Pass("signed in", fmt.Sprintf("agy lists %d models for this login", len(ids)))
	}
	if m := p.Model(); m != "" && ids == nil {
		p.Skip("model", m+": no model list without a sign-in")
	} else {
		p.Listed(&registry.ModelList{IDs: ids})
	}
	terms(p)
}

// models runs `agy models` as an agent's session would (with an opted-in
// key, in API-key mode), which fetches the list the signed-in account (or
// API key) is served: it proves the login without a model request.
func models(ctx context.Context, p registry.Prober) ([]string, error) {
	res, err := p.Run(ctx, &registry.ProbeCommand{Args: SubcommandArgs(p.Env(), "models")})
	if err != nil || res.ExitCode != 0 {
		return nil, errors.New(registry.ErrText(err, res))
	}
	var ids []string
	for _, line := range strings.Split(res.Stdout, "\n") {
		if id, _, ok := strings.Cut(line, "\t"); ok && id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("agy models listed nothing")
	}
	return ids, nil
}

// terms is the consumer-terms caveat: Google's terms don't allow driving
// agy from another program on a consumer sign-in. It warns and never
// refuses; the choice is the user's.
func terms(p registry.Prober) {
	if p.KeyOptIn(apiKeyVar) {
		p.Warn("terms", "GEMINI_API_KEY (api_key_opt_in) is in this shell, billed per token within Google's terms; "+
			"without it the service's agy falls back to your Google sign-in", p.ServiceKeyFix(apiKeyVar))
		return
	}
	p.Warn("terms", "agy runs on your Google sign-in: Google's consumer terms don't allow driving agy "+
		"from another program, and accounts have been suspended for it",
		"use a GEMINI_API_KEY from a billed Cloud project, with harnesses.agy.api_key_opt_in: true; "+
			"slop-bot runs agy either way, the choice is yours")
}
