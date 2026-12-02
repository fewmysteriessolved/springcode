package session

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"io"
	"os"
	"os/exec"
	"testing"
)

func TestTitleWriteFailures(t *testing.T) {
	for _, part := range []int{1, 2} {
		for _, short := range []bool{true, false} {
			t.Run(fmt.Sprintf("part%d/short%t", part, short), func(t *testing.T) {
				_, x := newSess(t)
				turn(t, x, "original")
				before, err := os.ReadFile(x.path)
				must(t, err)
				meta := x.Meta
				original := writeFile
				defer func() { writeFile = original }()
				calls := 0
				want := errors.New("injected write error")
				if short {
					want = io.ErrShortWrite
				}
				writeFile = func(f *os.File, b []byte) (int, error) {
					calls++
					if calls != part {
						return original(f, b)
					}
					n, err := original(f, b[:len(b)/2])
					if err != nil || short {
						return n, err
					}
					return n, want
				}
				if err := x.SetTitle("replacement"); !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
				after, err := os.ReadFile(x.path)
				must(t, err)
				if !bytes.Equal(before, after) || x.Meta != meta {
					t.Fatal("failed rewrite changed session")
				}
			})
		}
	}
}

func TestProcessTransactions(t *testing.T) {
	if id := os.Getenv("SESSION_TX_TEST_ID"); id != "" {
		st := Store{Root: os.Getenv("SESSION_TX_TEST_ROOT")}
		x, err := st.Open(id)
		must(t, err)
		for i := 0; i < 10; i++ {
			text := fmt.Sprintf("%d:%d", os.Getpid(), i)
			must(t, x.Append(provider.Message{Role: provider.User, Content: text}))
			must(t, x.SetTitle(text))
		}
		return
	}
	st, x := newSess(t)
	var cmds []*exec.Cmd
	for i := 0; i < 4; i++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestProcessTransactions$")
		cmd.Env = append(os.Environ(), "SESSION_TX_TEST_ID="+x.Meta.ID, "SESSION_TX_TEST_ROOT="+st.Root)
		cmd.Stderr = os.Stderr
		cmd.Stdout = os.Stdout
		must(t, cmd.Start())
		cmds = append(cmds, cmd)
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("transaction child: %v", err)
		}
	}
	if t.Failed() {
		return
	}
	x = reopen(t, st, x)
	steps := x.Steps()
	history := x.History()
	if len(steps) != 40 || len(history) != 40 {
		t.Fatalf("steps %d messages %d", len(steps), len(history))
	}
	for i, h := range history {
		if h.N != i+1 || h.Step != i+1 || steps[i].N != i+1 || steps[i].Text != h.Message.Content {
			t.Fatalf("inconsistent message %d: %+v", i, h)
		}
	}
}
