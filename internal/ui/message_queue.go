package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type pendingMessage struct {
	text   string
	after  bool
	images []clipImage // clipboard and pasted-path images, named by markers in text
}
type messageQueue struct {
	mu    sync.Mutex
	items []*pendingMessage
}

func userMessage(s string) provider.Message { return provider.Message{Role: provider.User, Content: s} }

// deliver adds the next-step messages to the session before a request.
// resolve turns a message's text into the user message an idle submission
// would make (resolving @path mentions through the agent's permission-checked
// read); nil keeps the text as is.
func (q *messageQueue) deliver(ctx context.Context, resolve func(context.Context, string, []provider.Image) (provider.Message, error), appendMessage func(provider.Message) error) error {
	// Resolving may wait on a permission prompt, so the lock is not held
	// meanwhile: the UI keeps drawing and queueing. The messages are taken out
	// first and the undelivered ones put back at the front on failure.
	q.mu.Lock()
	var take, keep []*pendingMessage
	for _, m := range q.items {
		if m.after {
			keep = append(keep, m)
		} else {
			take = append(take, m)
		}
	}
	q.items = keep
	q.mu.Unlock()
	for i, m := range take {
		err := ctx.Err()
		var msg provider.Message
		if err == nil {
			msg = userMessage(m.text)
			msg.Images = imagesOf(m.images)
			if resolve != nil {
				msg, err = resolve(ctx, m.text, msg.Images)
				if err == nil {
					// An interrupt can answer a pending prompt "no", which
					// resolves without an error: the message still goes back.
					err = ctx.Err()
				}
			}
		}
		if err == nil {
			err = appendMessage(msg)
		}
		if err != nil {
			q.mu.Lock()
			q.items = append(slices.Clone(take[i:]), q.items...)
			q.mu.Unlock()
			return err
		}
	}
	return nil
}
func (a *app) enqueue(text string, after bool) bool {
	if !a.running || strings.TrimSpace(text) == "" || a.cancelled {
		return false
	}
	text, clips, ok := a.queueText(text)
	if !ok {
		return false
	}
	a.rememberPrompt(text)
	q := &a.waiting
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items = append(q.items, &pendingMessage{text, after, clips})
	return true
}

// queueText expands the composer's markers for a queued message and takes the
// clipboard images it names. A pasted image path stays an @path mention, which
// the agent resolves through the read tool (and its permissions) as when idle.
func (a *app) queueText(text string) (string, []clipImage, bool) {
	text = a.expandPastes(text)
	clips := a.takeClipImages(text)
	a.resetPastes()
	return text, clips, true
}

func (q *messageQueue) popMsg() (pendingMessage, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return pendingMessage{}, false
	}
	m := q.items[0]
	q.items = q.items[1:]
	return *m, true
}

// startQueued starts a turn with the oldest waiting message and its images.
func (a *app) startQueued() tea.Cmd {
	m, _ := a.waiting.popMsg()
	if a.deps.Agent != nil {
		a.deps.Agent.QueueImages(imagesOf(m.images))
	}
	return a.startTurn(m.text)
}

// restoreWaiting puts the waiting messages back in the input, each image
// with its message under a fresh [Image N] marker.
func (a *app) restoreWaiting() {
	var drafts []string
	var kept []clipImage
	renumber := func(text string, clips []clipImage) string {
		var pairs []string
		for _, c := range clips {
			marker := fmt.Sprintf("[Image %d]", len(kept)+1)
			pairs = append(pairs, c.marker, marker)
			kept = append(kept, clipImage{marker, c.img})
		}
		return strings.NewReplacer(pairs...).Replace(text)
	}
	for {
		m, ok := a.waiting.popMsg()
		if !ok {
			break
		}
		drafts = append(drafts, renumber(m.text, m.images))
	}
	if len(drafts) == 0 {
		return
	}
	cur := a.expandPastes(a.input.Value())
	curClips := a.takeClipImages(cur)
	if cur != "" {
		drafts = append(drafts, renumber(cur, curClips))
	}
	a.resetPastes()
	a.clipImages = make(map[string]provider.Image)
	for _, c := range kept {
		a.clipImages[c.marker] = c.img
	}
	a.shellMode = false
	a.input.SetValue(strings.Join(drafts, "\n"))
}
func (q *messageQueue) view() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	var lines []string
	for i, m := range q.items {
		phase := "next step"
		if m.after {
			phase = "after turn"
		}
		lines = append(lines, fmt.Sprintf("┊ %d %s  %s", i+1, phase, m.text))
	}
	return strings.Join(lines, "\n")
}
func (a *app) queueArgs(s string) tea.Cmd {
	if !a.enqueue(s, true) {
		a.note("queue requires an active turn and a message")
	}
	return nil
}
func (a *app) manageQueue(s string) tea.Cmd {
	parts := strings.SplitN(strings.TrimSpace(s), " ", 3)
	if len(parts) >= 2 {
		n, err := strconv.Atoi(parts[1])
		q := &a.waiting
		q.mu.Lock()
		if err == nil && n > 0 && n <= len(q.items) {
			target := q.items[n-1]
			switch parts[0] {
			case "remove":
				q.items = append(q.items[:n-1], q.items[n:]...)
				q.mu.Unlock()
				return nil
			case "edit":
				if len(parts) == 3 && strings.TrimSpace(parts[2]) != "" {
					q.mu.Unlock()
					text, clips, ok := a.queueText(parts[2])
					if !ok {
						return nil
					}
					q.mu.Lock()
					defer q.mu.Unlock()
					if slices.Contains(q.items, target) { // not delivered meanwhile
						target.text, target.images = mergeEdit(text, target.images, clips)
					}
					return nil
				}
			}
		}
		q.mu.Unlock()
	}
	a.note("/queued edit NUMBER TEXT or /queued remove NUMBER")
	return nil
}

// mergeEdit keeps the entry's images whose marker is still in the new text and
// adds the new clipboard ones. An old image whose marker a new image took gets
// a fresh marker, appended to the text, so both survive.
func mergeEdit(text string, old, added []clipImage) (string, []clipImage) {
	taken := map[string]bool{}
	for _, c := range added {
		taken[c.marker] = true
	}
	all := slices.Clone(added)
	var clash []clipImage
	for _, c := range old {
		switch {
		case !strings.Contains(text, c.marker):
			// the edit removed it
		case taken[c.marker]:
			clash = append(clash, c)
		default:
			all = append(all, c)
			taken[c.marker] = true
		}
	}
	for _, c := range clash {
		n := 1
		for taken[fmt.Sprintf("[Image %d]", n)] || strings.Contains(text, fmt.Sprintf("[Image %d]", n)) {
			n++
		}
		marker := fmt.Sprintf("[Image %d]", n)
		taken[marker] = true
		all = append(all, clipImage{marker, c.img})
		text += " " + marker
	}
	return text, all
}

type userShellResult struct {
	session *session.Session
	text    string
}

func (a *app) userShell(command string) tea.Cmd {
	a.shellMode = false
	a.shellBusy = true
	a.input.Reset()
	a.pastes, a.clipImages = nil, nil
	a.rememberPrompt("!" + command)
	var sess *session.Session
	dir := ""
	if a.deps.Agent != nil {
		sess = a.deps.Agent.Session
		dir = a.deps.Agent.Dir
	}
	limit := a.shellLimit
	if limit <= 0 {
		limit = tool.DefaultTimeout
	}
	ctx, stop := context.WithTimeout(context.Background(), limit)
	a.shellStop = stop
	return func() tea.Msg {
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 200 * time.Millisecond
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		err := cmd.Run()
		text := "User shell: !" + command + "\n" + tool.Cap(buf.String())
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			text += fmt.Sprintf("\n[timed out after %s]", limit)
		case ctx.Err() != nil:
			text += "\n[cancelled]"
		case err != nil:
			text += "\n" + err.Error()
		}
		return userShellResult{sess, text}
	}
}
