// Package permission decides whether a tool call is allowed, needs the
// user's approval, or is denied.
package permission

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
)

// Request is one thing a tool call wants to do.
type Request struct {
	Action string
	// Resources are what the action touches. With none, the request is
	// decided once against "", which universal rules match; an Inner one is
	// allowed.
	Resources []string
	Save      []string // what "always" persists; nil: session only
	Inner     bool     // only a non-universal configured rule counts, when it is the last match; else allow
	DenyOnly  bool     // only a deny counts
	// Alias is another name of a DenyOnly request's one resource: a rule for
	// either matches. It only counts for matching and is never saved or shown.
	Alias    string
	NoAlways bool // "always" answers, given or saved, do not settle it
}

// CanAlways reports whether an "always" answer may be offered: for a shell
// request only when what it saves covers every resource.
func (q Request) CanAlways() bool {
	if q.NoAlways || q.Inner {
		return false
	}
	if q.Save == nil && NormalizeAction(q.Action) != "shell" {
		return true
	}
	for _, res := range q.Resources {
		if !slices.ContainsFunc(q.Save, func(p string) bool { return Match(res, p, false) }) {
			return false
		}
	}
	return len(q.Save) > 0 && len(q.Resources) > 0
}

// Decision is the outcome for a whole call. Asks holds the requests that
// came out ask, and By the first rule that gave Effect.
type Decision struct {
	Effect string
	Asks   []Request
	By     Rule
}

// Mode picks the default rules: auto (the zero value) or manual. It may be
// switched while agents run.
type Mode struct{ manual atomic.Bool }

func (m *Mode) Manual() bool          { return m.manual.Load() }
func (m *Mode) SetManual(manual bool) { m.manual.Store(manual) }

// Set is the configured rules. Switches, keyed by action, are the rules for
// an action as a whole that /config changes. Locked, keyed the same, are
// rules of the switches' own file that keep an action from having one.
type Set struct {
	Global, Project []Rule
	Switches        map[string]Rule
	Locked          map[string]Rule
	// ToolSwitches are the entries of the config's tools map that choose the
	// file tools of a model: apply_patch, edit and write, each as
	// written (patch is still edit's rule). Everything else under tools is a rule.
	ToolSwitches map[string]bool
}

// Saver keeps "always" answers across sessions.
type Saver interface {
	Rules() []Rule
	Add([]Rule) error
}

var (
	envRules = []Rule{
		{Action: "read", Resource: "*.env", Effect: Ask},
		{Action: "read", Resource: "*.env.*", Effect: Ask},
		{Action: "read", Resource: "*.env.example", Effect: Allow},
	}
	autoDefaults   = append([]Rule{{Action: "*", Resource: "*", Effect: Allow}}, envRules...)
	manualDefaults = append([]Rule{
		{Action: "*", Resource: "*", Effect: Ask},
		{Action: "read", Resource: "*", Effect: Allow},
		{Action: "glob", Resource: "*", Effect: Allow},
		{Action: "grep", Resource: "*", Effect: Allow},
		{Action: "list", Resource: "*", Effect: Allow},
		{Action: "skill", Resource: "*", Effect: Allow},
		{Action: "subagent", Resource: "*", Effect: Allow},
		{Action: "todowrite", Resource: "*", Effect: Allow},
		{Action: "question", Resource: "*", Effect: Allow},
	}, envRules...)
)

// Rules is an ordered rule list, the last match winning: the mode's
// defaults, the global rules, the project's, then each With. Configured
// rules are kept apart from the session's "always" grants, so With can pass
// them on without the grants.
//
// Copies of a Rules value share its state and its lock, so one goroutine may
// SetSwitch or grant while another decides (the UI changes rules while an
// agent runs). The zero value has no defaults: everything asks.
type Rules struct {
	mode  *Mode
	saved Saver
	s     *state
}

type state struct {
	mu       sync.RWMutex
	global   []Rule // never changed in place
	layers   []Rule // project rules, then each With; never changed in place
	switches map[string]Rule
	granted  map[string]bool
}

// NewRules layers set over m's defaults. A nil m is auto; saved may be nil.
func NewRules(m *Mode, set Set, saved Saver) Rules {
	if m == nil {
		m = new(Mode)
	}
	s := &state{global: normalized(set.Global), layers: normalized(set.Project), switches: map[string]Rule{}, granted: map[string]bool{}}
	for key, sw := range set.Switches {
		sw.Action, sw.Resource, sw.Effect = NormalizeAction(key), "*", known(sw.Effect)
		// Two keys for one action: the stricter applies.
		if old, ok := s.switches[sw.Action]; !ok || severity(sw.Effect) > severity(old.Effect) {
			s.switches[sw.Action] = sw
		}
	}
	return Rules{mode: m, saved: saved, s: s}
}

// init gives a zero Rules its state.
func (r *Rules) init() {
	if r.s == nil {
		r.s = &state{switches: map[string]Rule{}, granted: map[string]bool{}}
	}
}

// With returns a copy of r with extra layered over its configured rules. It
// shares r's mode and saved answers, but not r's "always" grants: those are
// per agent. Later switches on either do not reach the other.
func (r Rules) With(extra []Rule) Rules {
	r.init()
	r.s.mu.RLock()
	defer r.s.mu.RUnlock()
	s := &state{global: r.s.global, switches: make(map[string]Rule, len(r.s.switches)), granted: map[string]bool{}}
	s.layers = append(append([]Rule{}, r.s.layers...), normalized(extra)...)
	for k, v := range r.s.switches {
		s.switches[k] = v
	}
	return Rules{mode: r.mode, saved: r.saved, s: s}
}

// Mode is the mode r shares with every Rules made from it by With.
func (r Rules) Mode() *Mode { return r.mode }

func (r Rules) defaults() []Rule {
	switch {
	case r.mode == nil:
		return nil
	case r.mode.Manual():
		return manualDefaults
	}
	return autoDefaults
}

// switchFor is the switch deciding action: of those covering it the most
// specific, which is the action's own or else the longest pattern.
func (s *state) switchFor(action string) (Rule, bool) {
	if sw, ok := s.switches[action]; ok {
		return sw, true
	}
	var best Rule
	found := false
	for key, sw := range s.switches {
		if Match(action, key, false) && (!found || len(key) > len(best.Action) ||
			len(key) == len(best.Action) && key > best.Action) {
			best, found = sw, true
		}
	}
	return best, found
}

// configured is the rules for action without the defaults. The action's
// switch goes after the last universal global rule it covers, below the
// patterned ones; a deny goes after all global rules, so that no patterned
// allow weakens it.
func (s *state) configured(action string) []Rule {
	out := make([]Rule, 0, len(s.global)+len(s.layers)+1)
	if sw, ok := s.switchFor(action); ok {
		at := 0
		for i, g := range s.global {
			if sw.Effect == Deny || Universal(g.Resource) && Match(sw.Action, g.Action, false) {
				at = i + 1
			}
		}
		out = append(append(append(out, s.global[:at]...), sw), s.global[at:]...)
	} else {
		out = append(out, s.global...)
	}
	return append(out, s.layers...)
}

// last is the last of rules matching one of the names; without one, nothing
// matched.
func last(rules []Rule, action string, names ...string) (Rule, bool) {
	for i := len(rules) - 1; i >= 0; i-- {
		for _, name := range names {
			if rules[i].matches(action, name) {
				return rules[i], true
			}
		}
	}
	return Rule{Action: action, Resource: "*", Effect: Ask}, false
}

// decider evaluates one request against a fixed view of the rules.
type decider struct {
	configured, defaults []Rule
	granted              bool
	saved                func() []Rule
}

func (r Rules) decider(action string) decider {
	d := decider{defaults: r.defaults(), saved: func() []Rule { return nil }}
	if r.s != nil {
		r.s.mu.RLock()
		d.configured, d.granted = r.s.configured(action), r.s.granted[action]
		r.s.mu.RUnlock()
	}
	if r.saved != nil {
		d.saved = r.saved.Rules
	}
	return d
}

func (d decider) rule(action string, names ...string) Rule {
	by, ok := last(d.configured, action, names...)
	if !ok {
		by, _ = last(d.defaults, action, names...)
	}
	return by
}

// resource decides one resource of a request.
func (d decider) resource(q Request, resource string) Rule {
	allow := Rule{Action: q.Action, Resource: "*", Effect: Allow}
	if q.Inner {
		by, ok := last(d.configured, q.Action, resource)
		if !ok || Universal(by.Resource) || q.DenyOnly && by.Effect != Deny {
			return allow
		}
		return by
	}
	names := []string{resource}
	if q.DenyOnly && q.Alias != "" {
		names = append(names, q.Alias)
	}
	by := d.rule(q.Action, names...)
	if by.Effect != Ask {
		return by
	}
	switch {
	case q.DenyOnly:
		return allow
	case q.NoAlways:
		return by
	case d.granted:
		return allow
	}
	for _, s := range d.saved() {
		if s.Effect == Allow && s.matches(q.Action, resource) {
			return s
		}
	}
	return by
}

// Decide gives the effect of a call: deny beats ask beats allow across its
// requests and their resources. Saved rules and session grants only turn an
// ask into allow.
func (r Rules) Decide(reqs ...Request) Decision {
	out := Decision{Effect: Allow}
	decided := false
	for _, q := range reqs {
		q.Action = NormalizeAction(q.Action)
		if q.Inner {
			q.NoAlways = true
		}
		d := r.decider(q.Action)
		worst := 0
		resources := q.Resources
		if len(resources) == 0 && !q.Inner {
			resources = []string{""}
		}
		for _, res := range resources {
			by := d.resource(q, res)
			n := severity(by.Effect)
			worst = max(worst, n)
			if !decided || n > severity(out.Effect) {
				out.Effect, out.By, decided = by.Effect, by, true
			}
		}
		if worst == severity(Ask) {
			out.Asks = append(out.Asks, q)
		}
	}
	return out
}

var errNoSaver = errors.New("there is no place to save always answers")

// Always records an "always" answer. What a request wants saved goes to the
// Saver; without one that fails. The others are granted for the session, for
// every resource of the action, unless saving fails.
func (r *Rules) Always(asks []Request) error {
	r.init()
	var save []Rule
	var grant []string
	for _, q := range asks {
		action := NormalizeAction(q.Action)
		switch {
		case q.NoAlways || q.Inner:
		case q.Save != nil:
			for _, p := range q.Save {
				save = append(save, Rule{Action: action, Resource: p, Effect: Allow})
			}
		default:
			grant = append(grant, action)
		}
	}
	if len(save) > 0 {
		if r.saved == nil {
			return errNoSaver
		}
		if err := r.saved.Add(save); err != nil {
			return err
		}
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	for _, a := range grant {
		r.s.granted[a] = true
	}
	return nil
}

// ClearGrants ends the session's "always" grants. What is saved stays.
func (r *Rules) ClearGrants() {
	r.init()
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	clear(r.s.granted)
}

// SetSwitch sets an action's switch, for this Rules value and any copy
// sharing its state, replacing an "always" grant for it. /config uses it.
// A deny goes after all global rules, so until a restart, when the saved
// deny is read in file order, it is stricter than the patterned allows.
func (r *Rules) SetSwitch(action, effect string) {
	r.init()
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	action = NormalizeAction(action)
	sw := r.s.switches[action]
	sw.Action, sw.Resource, sw.Effect = action, "*", known(effect)
	r.s.switches[action] = sw
	delete(r.s.granted, action)
}

// Switch is the effect an action has as a whole, and the file of the rule
// that decides it: the last one for every resource, else ask.
func (r Rules) Switch(action string) (effect, source string) {
	by := r.Deciding(action)
	return by.Effect, by.Source
}

// Deciding is the rule that decides an action as a whole: the last one for
// every resource. Without one it is an unsourced ask.
func (r Rules) Deciding(action string) Rule {
	action = NormalizeAction(action)
	d := r.decider(action)
	for _, rules := range [][]Rule{d.configured, d.defaults} {
		for i := len(rules) - 1; i >= 0; i-- {
			if by := rules[i]; Universal(by.Resource) && Match(action, by.Action, false) {
				return by
			}
		}
	}
	return Rule{Action: action, Resource: "*", Effect: Ask}
}

// HasDeny reports whether some resource of the action can be decided deny
// by the configured rules: a deny that a later rule for all of its resources
// (all resources of the action, or the same pattern) overrides does not
// count. A pattern that only partly covers another is not looked at, so a
// deny it shadows may still count (never the other way round).
func (r Rules) HasDeny(action string) bool {
	action = NormalizeAction(action)
	rules := r.decider(action).configured
	for i, c := range rules {
		if c.Effect != Deny || !Match(action, c.Action, false) {
			continue
		}
		overridden := false
		for _, later := range rules[i+1:] {
			if (Universal(later.Resource) || later.Resource == c.Resource) && Match(action, later.Action, false) {
				overridden = true
				break
			}
		}
		if !overridden {
			return true
		}
	}
	return false
}
