package webapi

// FirstRun is GET /api/firstrun: the first-run setup the workspace is still
// offering, with everything the page shows of it. Pending false is a workspace
// with nothing to offer; every other field is then empty.
type FirstRun struct {
	Pending bool `json:"pending"`
	// Agents are the known agent CLIs, usable or not.
	Agents []FirstRunAgent `json:"agents"`
	// Agent is the preselected one, empty when none is usable.
	Agent string `json:"agent"`
	// AskAgent is whether the agent screen is shown: not when exactly one
	// agent is usable.
	AskAgent bool `json:"askAgent"`
}

// FirstRunAgent is one agent CLI as the setup offers it.
type FirstRunAgent struct {
	Name string `json:"name"`
	// Status is "usable", "not installed" or "signed out".
	Status string `json:"status"`
	// Hint says what to do about an agent that is not usable.
	Hint string `json:"hint,omitempty"`
	// Models are what the model screen offers; [] when not usable. Model
	// is the one it preselects.
	Models []string `json:"models"`
	Model  string   `json:"model,omitempty"`
}

// FirstRunRequest is POST /api/firstrun: the person's answer, or a skip.
// The answer is written as the workspace's default agent and model.
type FirstRunRequest struct {
	Skip  bool   `json:"skip,omitempty"`
	Agent string `json:"agent,omitempty"`
	Model string `json:"model,omitempty"`
}

// FirstRunDone answers a POST: the notice to show.
type FirstRunDone struct {
	Notice string `json:"notice"`
}
