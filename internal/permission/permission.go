// Package permission decides whether a tool call is allowed, needs the
// user's approval, or is denied.
package permission

const (
	Allow = "allow"
	Ask   = "ask"
	Deny  = "deny"
)

// Rules maps an action to allow, ask or deny. Configured rules (defaults,
// config, Set) are kept apart from the session's "always" grants (Allow),
// so With can pass the configured rules on without the grants.
type Rules struct {
	byAction map[string]string
	granted  map[string]bool
}

var defaults = map[string]string{
	"read": Allow, "glob": Allow, "grep": Allow, "list": Allow,
	"write": Ask, "edit": Ask, "shell": Ask,
	// Launching a sub-agent only starts work; each of its tool calls is
	// still decided by its own rules.
	"subagent": Allow,
}

// NewRules layers a config permission map over the defaults. The config key
// "bash" is an alias for the shell action. As in opencode, the "edit" key
// governs both edit and write; an explicit valid "write" key still wins.
// Invalid values are ignored.
func NewRules(cfg map[string]string) Rules {
	by := make(map[string]string, len(defaults))
	for k, v := range defaults {
		by[k] = v
	}
	layer(by, cfg)
	return Rules{byAction: by, granted: map[string]bool{}}
}

// With returns a copy of r's configured rules with cfg layered over it, by
// the same key rules as NewRules. r's "always" grants are not carried over:
// grants are per agent. r is not changed, and the copy shares no map with r.
func (r Rules) With(cfg map[string]string) Rules {
	by := make(map[string]string, len(r.byAction)+len(cfg))
	for k, v := range r.byAction {
		by[k] = v
	}
	layer(by, cfg)
	return Rules{byAction: by, granted: map[string]bool{}}
}

func layer(by, cfg map[string]string) {
	for k, v := range cfg {
		if v != Allow && v != Ask && v != Deny {
			continue
		}
		switch k {
		case "bash":
			k = "shell"
		case "edit":
			if w := cfg["write"]; w != Allow && w != Ask && w != Deny {
				by["write"] = v
			}
		}
		by[k] = v
	}
}

// Decide returns "allow", "ask" or "deny" for an action. Unknown actions ask.
func (r Rules) Decide(action, resource string) string {
	if r.granted[action] {
		return Allow
	}
	if v, ok := r.byAction[action]; ok {
		return v
	}
	return Ask
}

// Allow grants an action for this Rules value (and any copy sharing its
// maps). Used for "always this session".
func (r *Rules) Allow(action string) {
	if r.granted == nil {
		r.granted = map[string]bool{}
	}
	r.granted[action] = true
	// write and edit share one permission, so "always" on either covers both.
	switch action {
	case "edit":
		r.granted["write"] = true
	case "write":
		r.granted["edit"] = true
	}
}

// Set gives an action a decision ("bash" means shell), for this Rules value
// and any copy sharing its maps, replacing an "always" grant for it.
// /config uses it.
func (r *Rules) Set(action, decision string) {
	if r.byAction == nil {
		r.byAction = map[string]string{}
	}
	if action == "bash" {
		action = "shell"
	}
	r.byAction[action] = decision
	delete(r.granted, action)
}
