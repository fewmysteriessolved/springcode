package tool

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func qArgs(n, opts int, header string) json.RawMessage {
	var qs []m
	for i := 0; i < n; i++ {
		var os []m
		for j := 0; j < opts; j++ {
			os = append(os, m{"label": "o", "description": "d"})
		}
		qs = append(qs, m{"question": "q" + string(rune('1'+i)), "header": header, "options": os})
	}
	b, _ := json.Marshal(m{"questions": qs})
	return b
}

func runQ(args json.RawMessage, ask func(context.Context, []Question) ([][]string, error)) (Result, error) {
	return NewQuestion().Run(Context{Ctx: context.Background(), Ask: ask}, args)
}

func TestQuestionResultText(t *testing.T) {
	ask := func(_ context.Context, qs []Question) ([][]string, error) {
		return [][]string{{"a", "b"}, nil}, nil
	}
	res, err := runQ(qArgs(2, 2, "h"), ask)
	want := `User has answered your questions: "q1"="a, b", "q2"="Unanswered". You can now continue with the user's answers in mind.`
	if err != nil || res.Output != want {
		t.Fatalf("%q, %v; want %q", res.Output, err, want)
	}
	res, _ = runQ(qArgs(1, 2, "h"), func(context.Context, []Question) ([][]string, error) { return [][]string{{"x"}}, nil })
	if !strings.Contains(res.Output, `"q1"="x"`) {
		t.Errorf("single: %q", res.Output)
	}
}

func TestQuestionDismissed(t *testing.T) {
	_, err := runQ(qArgs(1, 1, "h"), func(context.Context, []Question) ([][]string, error) { return nil, ErrDismissed })
	if !errors.Is(err, ErrDismissed) || err.Error() != "The user dismissed this question" {
		t.Errorf("err = %v", err)
	}
}

func TestQuestionValidation(t *testing.T) {
	ask := func(context.Context, []Question) ([][]string, error) { t.Error("asked"); return nil, nil }
	for name, a := range map[string]json.RawMessage{
		"empty":     json.RawMessage(`{"questions":[]}`),
		"six":       qArgs(6, 1, "h"),
		"nine opts": qArgs(1, 9, "h"),
		"header":    qArgs(1, 1, strings.Repeat("x", 31)),
	} {
		if _, err := runQ(a, ask); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := runQ(qArgs(5, 8, strings.Repeat("x", 30)), func(context.Context, []Question) ([][]string, error) { return [][]string{{}, {}, {}, {}, {}}, nil }); err != nil {
		t.Errorf("limits: %v", err)
	}
}

func TestQuestionUnavailable(t *testing.T) {
	done := make(chan error, 1)
	go func() { _, err := runQ(qArgs(1, 1, "h"), nil); done <- err }()
	select {
	case err := <-done:
		if err == nil || err.Error() != "question is not available here: no user to ask. Decide yourself and say what you assumed." {
			t.Errorf("err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked")
	}
}

func TestQuestionRequests(t *testing.T) {
	rs, err := NewQuestion().Requests(Context{}, qArgs(1, 1, "h"))
	if err != nil || len(rs) != 1 || rs[0].Action != "question" || rs[0].Resources[0] != "*" {
		t.Errorf("%v %v", rs, err)
	}
}
