package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"gopkg.in/yaml.v3"
)

// frontJSON is the YAML front matter as a JSON object, its keys in the order
// of the file. Every value starts on the line it had in the YAML, so that
// a line in the JSON is a line of the file less the opening "---".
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
	w := jsonWriter{line: 1}
	w.node(n)
	return w.b.Bytes(), nil
}

type jsonWriter struct {
	b    bytes.Buffer
	line int // of the JSON being written
}

// to moves to line, if not past it.
func (w *jsonWriter) to(line int) {
	for ; w.line < line; w.line++ {
		w.b.WriteByte('\n')
	}
}

func (w *jsonWriter) node(n *yaml.Node) {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	w.to(n.Line)
	switch n.Kind {
	case yaml.MappingNode:
		w.b.WriteByte('{')
		for i := 0; i+1 < len(n.Content); i += 2 {
			if i > 0 {
				w.b.WriteByte(',')
			}
			k := n.Content[i]
			w.to(k.Line)
			key, _ := json.Marshal(k.Value)
			w.b.Write(key)
			w.b.WriteByte(':')
			w.node(n.Content[i+1])
		}
		w.b.WriteByte('}')
	case yaml.SequenceNode:
		w.b.WriteByte('[')
		for i, c := range n.Content {
			if i > 0 {
				w.b.WriteByte(',')
			}
			w.node(c)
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
}
