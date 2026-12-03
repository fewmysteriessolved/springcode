package config

import "strings"

// takeTitles checks the file's `titles` (true or false) and `small_model`
// (provider/model); a bad value is left out with a note.
func (d *doc) takeTitles() {
	if v, ok := d.tree["titles"]; ok {
		if _, isBool := v.(bool); !isBool {
			d.skip(d.tree, notAn("true or false", v), "titles")
		}
	}
	if v, ok := d.tree["small_model"]; ok {
		s, isStr := v.(string)
		if pid, name, found := strings.Cut(s, "/"); !isStr || !found || pid == "" || name == "" {
			d.skip(d.tree, "must be provider/model", "small_model")
		}
	}
}

// titleSettings reads the merged tree: titles are on unless turned off.
func titleSettings(tree map[string]any) (titles bool, smallModel string) {
	titles = true
	if b, ok := tree["titles"].(bool); ok {
		titles = b
	}
	if s, ok := tree["small_model"].(string); ok {
		smallModel, _ = ParseModelRef(s)
	}
	return titles, smallModel
}
