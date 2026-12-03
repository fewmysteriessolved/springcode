package agent

import (
	"context"
	"github.com/fewmysteriessolved/springcode/internal/compact"
	"regexp"
	"strings"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/usage"
	"github.com/fewmysteriessolved/springcode/prompts"
)

const (
	// titleTimeout bounds the whole title request.
	titleTimeout = 30 * time.Second
	// titleInputRunes is how much of the first message the model is shown.
	titleInputRunes = 2000
)

// titleJob is the naming of a session whose first-message title was just
// written. It is set in the turn that wrote that title and taken by Run.
type titleJob struct {
	sess        *session.Session
	first, text string
	// What the goroutine needs of the agent, copied on the turn's goroutine:
	// the UI may switch the model or provider for the next turn.
	prov       provider.Provider
	model      string
	titleModel func() (provider.Provider, string)
	onTitle    func()
	meta       usage.Meta
}

var (
	titleThinkRe = regexp.MustCompile(`(?is)<think>.*?</think>`)
	titleOpenRe  = regexp.MustCompile(`(?i)<think>`)
	titleLabelRe = regexp.MustCompile(`(?i)^title\s*:\s*`)
	titleSpaceRe = regexp.MustCompile(`\s+`)
)

// cleanTitle is the title in the model's reply: thinking blocks are dropped
// (a reply with one that never closes has no title), then the first line
// that is not empty, without quotes, a "Title:" label or a final period. ""
// when there is none.
func cleanTitle(reply string) string {
	s := titleThinkRe.ReplaceAllString(reply, "")
	if titleOpenRe.MatchString(s) {
		return ""
	}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = titleLabelRe.ReplaceAllString(line, "")
		line = strings.Trim(line, " \t\"'`“”‘’«»")
		line = strings.TrimSpace(strings.TrimSuffix(line, "."))
		return titleSpaceRe.ReplaceAllString(line, " ")
	}
	return ""
}

// nameSession asks for a title and writes it unless the title changed
// meanwhile (a /rename). Any failure leaves the first-message title.
func (a *Agent) nameSession(j titleJob) {
	p, model := j.prov, j.model
	if j.titleModel != nil {
		if tp, tm := j.titleModel(); tp != nil {
			p, model = tp, tm
		}
	}
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(usage.WithKind(usage.WithMeta(context.Background(), j.meta), "title"), titleTimeout)
	defer cancel()
	text := j.text
	if r := []rune(text); len(r) > titleInputRunes {
		text = string(r[:titleInputRunes])
	}
	req := provider.Request{Model: model, Messages: []provider.Message{
		{Role: provider.System, Content: prompts.Title()},
		{Role: provider.User, Content: "Here is the first message of the conversation:\n\n" + compact.Wrap(compact.TagMessage, text) + "\n\nReply with only the title."},
	}}
	ch, err := p.Stream(ctx, req)
	if err != nil {
		return
	}
	var reply strings.Builder
	for e := range ch {
		switch e.Kind {
		case provider.TextDelta:
			reply.WriteString(e.Text)
		case provider.Done:
			if e.Err != nil {
				cancel()
				for range ch {
				}
				return
			}
		}
	}
	title := cleanTitle(reply.String())
	if title == "" {
		return
	}
	if ok, err := j.sess.SetTitleIf(j.first, title); ok && err == nil && j.onTitle != nil {
		j.onTitle()
	}
}
