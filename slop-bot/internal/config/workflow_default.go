package config

// RepoWorkflow is a repo's own team workflow default for new tickets the
// user files with it as their primary repo.
type RepoWorkflow struct {
	// Enabled is nil to inherit workflow.enabled.
	Enabled *bool `yaml:"enabled"`
}

// FromRepo is a team workflow default a repo's workflow.enabled set.
const FromRepo Source = "repo"

// WorkflowDefault is whether a new ticket the user files, without an
// explicit choice or a workflow hint, starts in the team workflow, and what
// decided it.
type WorkflowDefault struct {
	On bool
	// Source is FromRepo for a repo's own default, otherwise
	// workflow.enabled's: the file, the default, or the Settings page's
	// override.
	Source Source
	// Repo names the repo whose default it is, with FromRepo.
	Repo string
}

// WorkflowDefaultFor is the team workflow default for a new ticket the user
// files with primary as its primary (first) repo: that repo's own
// workflow.enabled, or workflow.enabled when it sets none, the ticket names
// no repo, or the repo isn't configured here.
func (c *Config) WorkflowDefaultFor(primary string) WorkflowDefault {
	if primary != "" {
		for i := range c.Repos {
			if r := &c.Repos[i]; r.Name == primary && r.Workflow.Enabled != nil {
				return WorkflowDefault{On: *r.Workflow.Enabled, Source: FromRepo, Repo: r.Name}
			}
		}
	}
	return WorkflowDefault{On: c.Workflow.Enabled, Source: (&effective{c: c}).source(KeyWorkflowEnabled)}
}

// WorkflowDefaultsOn reports whether any new ticket the user files could
// start in the team workflow by default: workflow.enabled, or some repo's
// own default, is on. What needs a workflow-capable setup before a ticket
// enters it by default asks this; a ticket explicitly put in the workflow
// needs one whatever this says.
func (c *Config) WorkflowDefaultsOn() bool {
	if c.Workflow.Enabled {
		return true
	}
	for i := range c.Repos {
		if e := c.Repos[i].Workflow.Enabled; e != nil && *e {
			return true
		}
	}
	return false
}
