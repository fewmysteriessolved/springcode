package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

// QuestionOption is one choice of a question.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// Question is one question the model asks the user.
type Question struct {
	Question string           `json:"question"`
	Header   string           `json:"header"`
	Options  []QuestionOption `json:"options"`
	Multiple bool             `json:"multiple,omitempty"`
}

// Limits of one question call.
const (
	MaxQuestions   = 5
	MaxOptions     = 8
	MaxHeaderRunes = 30
)

// ErrDismissed is what a dismissed question returns; the turn goes on.
var ErrDismissed = errors.New("The user dismissed this question")

type questionTool struct{}

// NewQuestion returns the question tool. Only runs with a user to ask
// register it.
func NewQuestion() Tool { return questionTool{} }

func (questionTool) Name() string { return "question" }

func (questionTool) Def() provider.ToolDef { return def("question") }

func (questionTool) Requests(Context, json.RawMessage) ([]permission.Request, error) {
	return []permission.Request{{Action: "question", Resources: []string{"*"}}}, nil
}

func (questionTool) Run(c Context, args json.RawMessage) (Result, error) {
	var in struct {
		Questions []Question `json:"questions"`
	}
	if err := parse(args, &in); err != nil {
		return Result{}, err
	}
	qs := in.Questions
	if len(qs) == 0 || len(qs) > MaxQuestions {
		return Result{}, fmt.Errorf("questions: give between 1 and %d questions, not %d", MaxQuestions, len(qs))
	}
	for i, q := range qs {
		switch {
		case strings.TrimSpace(q.Question) == "":
			return Result{}, fmt.Errorf("questions[%d]: question is empty", i)
		case utf8.RuneCountInString(q.Header) > MaxHeaderRunes:
			return Result{}, fmt.Errorf("questions[%d]: header is longer than %d characters", i, MaxHeaderRunes)
		case len(q.Options) > MaxOptions:
			return Result{}, fmt.Errorf("questions[%d]: at most %d options, not %d", i, MaxOptions, len(q.Options))
		}
	}
	if c.Ask == nil {
		return Result{}, errors.New("question is not available here: no user to ask. Decide yourself and say what you assumed.")
	}
	ctx := c.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	answers, err := c.Ask(ctx, qs)
	if err != nil {
		return Result{}, err
	}
	title := "1 question"
	if len(qs) > 1 {
		title = fmt.Sprintf("%d questions", len(qs))
	}
	return Result{Output: QuestionResultText(qs, answers), Title: title}, nil
}

// QuestionResultText is the result text of a call, as opencode words it.
func QuestionResultText(qs []Question, answers [][]string) string {
	parts := make([]string, len(qs))
	for i, q := range qs {
		a := "Unanswered"
		if i < len(answers) && len(answers[i]) > 0 {
			a = strings.Join(answers[i], ", ")
		}
		parts[i] = fmt.Sprintf(`"%s"="%s"`, q.Question, a)
	}
	return "User has answered your questions: " + strings.Join(parts, ", ") + ". You can now continue with the user's answers in mind."
}
