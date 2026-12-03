package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func TestMentionImageDeliveryRegression(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("done"), finish, "[DONE]"})
	a, dir := newAgent(t, m, nil)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.png"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if d := lastDone(t, drain(t, run(context.Background(), a, "describe @sample.png"))); d.Err != nil {
		t.Fatal(d.Err)
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data.Bytes())
	for _, raw := range m.Requests() {
		var req struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		for _, msg := range req.Messages {
			if msg.Role != "user" {
				continue
			}
			var parts []struct {
				Type     string
				ImageURL struct{ URL string } `json:"image_url"`
			}
			if json.Unmarshal(msg.Content, &parts) != nil {
				continue
			}
			for _, p := range parts {
				if p.Type == "image_url" && p.ImageURL.URL == want {
					return
				}
			}
		}
	}
	t.Fatal("no user image_url part carried the mentioned PNG to the provider")
}

func TestMentionDeniedDeliveryRegression(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("done"), finish, "[DONE]"})
	a, dir := newAgent(t, m, map[string]string{"read": "deny"})
	const secret = "denied-file-content-94d10"
	const prompt = "inspect @private.txt"
	if err := os.WriteFile(filepath.Join(dir, "private.txt"), []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	if d := lastDone(t, drain(t, run(context.Background(), a, prompt))); d.Err != nil {
		t.Fatal(d.Err)
	}
	requests := m.Requests()
	if len(requests) == 0 {
		t.Fatal("no provider request")
	}
	history, err := os.ReadFile(filepath.Join(dir, ".sessions", a.Session.Metadata().ID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{"provider": bytes.Join(requests, nil), "persisted history": history} {
		if !bytes.Contains(raw, []byte(prompt)) {
			t.Errorf("%s missing submitted prompt", name)
		}
		if bytes.Contains(raw, []byte(secret)) {
			t.Errorf("%s contains denied file contents", name)
		}
	}
}

// midTurn delivers text as a mid-turn message from BeforeRequest, the way the
// UI's message queue does, and returns the provider requests of the turn.
func midTurn(t *testing.T, a *Agent, m *testutil.MockServer, text string) (string, [][]byte) {
	t.Helper()
	done := false
	a.BeforeRequest = func(ctx context.Context, out chan<- Event) error {
		if done {
			return nil
		}
		done = true
		msg, err := a.ResolveMentions(ctx, out, text, nil)
		if err != nil {
			return err
		}
		return a.Session.Append(msg)
	}
	if d := lastDone(t, drain(t, run(context.Background(), a, "start"))); d.Err != nil {
		t.Fatal(d.Err)
	}
	return "", m.Requests()
}

func TestMidTurnMentionResolved(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("done"), finish, "[DONE]"})
	a, _ := newAgent(t, m, nil)
	_, reqs := midTurn(t, a, m, "also see @a.txt")
	if len(reqs) == 0 || !bytes.Contains(bytes.Join(reqs, nil), []byte("hello file")) {
		t.Fatalf("mid-turn @a.txt content not delivered: %s", bytes.Join(reqs, nil))
	}
}

func TestMidTurnMentionDenied(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("done"), finish, "[DONE]"})
	a, dir := newAgent(t, m, map[string]string{"read": "deny"})
	if err := os.WriteFile(filepath.Join(dir, "private.txt"), []byte("denied-secret-77"), 0600); err != nil {
		t.Fatal(err)
	}
	_, reqs := midTurn(t, a, m, "inspect @private.txt")
	all := bytes.Join(reqs, nil)
	if !bytes.Contains(all, []byte("inspect @private.txt")) {
		t.Error("message text missing")
	}
	if bytes.Contains(all, []byte("denied-secret-77")) {
		t.Error("denied file content leaked")
	}
	if !bytes.Contains(all, []byte("denied by config")) {
		t.Error("denial note missing from the delivered message")
	}
}
