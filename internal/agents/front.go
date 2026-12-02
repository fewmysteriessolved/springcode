package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"gopkg.in/yaml.v3"
)

// maxFrontJSON bounds the JSON a front matter may expand to: aliases can
// repeat a node without end.
const maxFrontJSON = 1 << 20

// frontError is a front matter that can't be turned into JSON. key is its
// top-level key whose value it is in, "" outside of them, and line the line
// of the front matter.
type frontError struct {
	key  string
	line int
	msg  string
}

func (e *frontError) Error() string { return e.msg }

// frontJSON is the YAML front matter as a JSON object, its keys in the order
// of the file. Merge keys (<<) and aliases are expanded as YAML says: an
// explicit key beats a merged one, an earlier merged mapping beats a later
// one, and merged keys come at the place of the <<. Every value starts on
// the line it had in the YAML, so that a line in the JSON is a line of the
// file less the opening "---".
func frontJSON(front string) ([]byte, error) {
	if strings.TrimSpace(front) == "" {
		return []byte("{}"), nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(front), &doc); err != nil {
		return nil, err
	}
	n := &doc
	if n.Kind == yaml.DocumentNode {
		if len(n.Content) == 0 {
			return []byte("{}"), nil
		}
		n = n.Content[0]
	}
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
		return []byte("{}"), nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, errors.New("the front matter must be a mapping")
	}
	// Reject excessive alias expansion before writing JSON. For other errors,
	// let the writer report the offending field and line first.
	var check any
	checkErr := n.Decode(&check)
	if checkErr != nil && strings.Contains(checkErr.Error(), "excessive aliasing") {
		return nil, checkErr
	}
	w := jsonWriter{line: 1, active: map[*yaml.Node]bool{}}
	if err := w.node(n, true); err != nil {
		return nil, err
	}
	if checkErr != nil {
		return nil, checkErr
	}
	return w.b.Bytes(), nil
}

type jsonWriter struct {
	b      bytes.Buffer
	line   int // of the JSON being written
	top    string
	active map[*yaml.Node]bool // the nodes being written: an alias to one is a loop
}

func (w *jsonWriter) fail(n *yaml.Node, msg string) error {
	return &frontError{key: w.top, line: n.Line, msg: msg}
}

// to moves to line, if not past it.
func (w *jsonWriter) to(line int) {
	for ; w.line < line; w.line++ {
		w.b.WriteByte('\n')
	}
}

// pair is an entry of a mapping, merges expanded.
type pair struct {
	key  string
	line int
	val  *yaml.Node
}

func resolve(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// pairs is the entries of mapping n.
func (w *jsonWriter) pairs(n *yaml.Node, merging map[*yaml.Node]bool) ([]pair, error) {
	explicit := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := resolve(n.Content[i]); k.Kind == yaml.ScalarNode && k.ShortTag() != "!!merge" {
			explicit[k.Value] = true
		}
	}
	var out []pair
	merged := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := resolve(n.Content[i]), n.Content[i+1]
		switch {
		case k.Kind != yaml.ScalarNode:
			return nil, w.fail(k, "a key must be a plain value")
		case k.ShortTag() != "!!merge":
			out = append(out, pair{k.Value, k.Line, v})
			continue
		}
		var srcs []*yaml.Node
		switch rv := resolve(v); rv.Kind {
		case yaml.MappingNode:
			srcs = []*yaml.Node{rv}
		case yaml.SequenceNode:
			for _, c := range rv.Content {
				if c = resolve(c); c.Kind != yaml.MappingNode {
					return nil, w.fail(c, "a merge (<<) takes mappings")
				}
				srcs = append(srcs, c)
			}
		default:
			return nil, w.fail(rv, "a merge (<<) takes a mapping or a list of them")
		}
		for _, src := range srcs {
			if merging[src] || w.active[src] && src != n {
				return nil, w.fail(src, "a mapping merges itself")
			}
			merging[src] = true
			sub, err := w.pairs(src, merging)
			delete(merging, src)
			if err != nil {
				return nil, err
			}
			for _, p := range sub {
				if !explicit[p.key] && !merged[p.key] {
					merged[p.key] = true
					out = append(out, p)
				}
			}
		}
	}
	return out, nil
}

func (w *jsonWriter) node(n *yaml.Node, top bool) error {
	n = resolve(n)
	if w.active[n] {
		return w.fail(n, "an alias refers to the node it is in")
	}
	if w.b.Len() > maxFrontJSON {
		return w.fail(n, "the front matter is too large once its aliases are expanded")
	}
	w.to(n.Line)
	switch n.Kind {
	case yaml.MappingNode:
		w.active[n] = true
		defer delete(w.active, n)
		ps, err := w.pairs(n, map[*yaml.Node]bool{n: true})
		if err != nil {
			return err
		}
		w.b.WriteByte('{')
		for i, p := range ps {
			if i > 0 {
				w.b.WriteByte(',')
			}
			w.to(p.line)
			key, _ := json.Marshal(p.key)
			w.b.Write(key)
			w.b.WriteByte(':')
			if top {
				w.top = p.key
			}
			if err := w.node(p.val, false); err != nil {
				return err
			}
		}
		if top {
			w.top = ""
		}
		w.b.WriteByte('}')
	case yaml.SequenceNode:
		w.active[n] = true
		defer delete(w.active, n)
		w.b.WriteByte('[')
		for i, c := range n.Content {
			if i > 0 {
				w.b.WriteByte(',')
			}
			if err := w.node(c, false); err != nil {
				return err
			}
		}
		w.b.WriteByte(']')
	default:
		var v any = n.Value
		switch n.ShortTag() {
		case "!!null":
			v = nil
		case "!!bool", "!!int", "!!float":
			var x any
			if n.Decode(&x) == nil {
				v = x
			}
		}
		out, err := json.Marshal(v)
		if err != nil { // .inf and .nan have no JSON form
			out, _ = json.Marshal(n.Value)
		}
		w.b.Write(out)
	}
	return nil
}
