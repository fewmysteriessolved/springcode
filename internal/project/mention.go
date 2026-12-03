package project

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var lineSuffix = regexp.MustCompile(`#([1-9][0-9]*)(?:-([1-9][0-9]*))?$`)

// MentionRange separates a trailing one-based, inclusive line selection.
func MentionRange(path string) (string, int, int, bool) {
	m := lineSuffix.FindStringSubmatch(path)
	if m == nil {
		return path, 0, 0, true
	}
	first, err := strconv.Atoi(m[1])
	if err != nil {
		return "", 0, 0, false
	}
	last := first
	if m[2] != "" {
		last, err = strconv.Atoi(m[2])
	}
	return path[:len(path)-len(m[0])], first, last, err == nil && last >= first
}

// FormatMention keeps a selected path unambiguous when embedded in prose.
func FormatMention(path string) string {
	if strings.IndexFunc(path, unicode.IsSpace) >= 0 || strings.ContainsAny(path, `"#`) {
		return "@" + strconv.Quote(path)
	}
	return "@" + path
}

type FileMention struct {
	Text, Path  string
	First, Last int
}

// FileMentions recognizes standalone @paths and @"quoted paths". A line
// selection follows the closing quote, so a quoted literal # stays in the path.
func FileMentions(text string) []FileMention {
	var result []FileMention
	for text = strings.TrimLeftFunc(text, unicode.IsSpace); text != ""; text = strings.TrimLeftFunc(text, unicode.IsSpace) {
		var quoted string
		prefix := 0
		if strings.HasPrefix(text, `@"`) {
			token, err := strconv.QuotedPrefix(text[1:])
			if err != nil {
				break
			}
			quoted, _ = strconv.Unquote(token)
			prefix = 1 + len(token)
		}
		end := strings.IndexFunc(text[prefix:], unicode.IsSpace)
		if end < 0 {
			end = len(text)
		} else {
			end += prefix
		}
		word := text[:end]
		text = text[end:]
		if word[0] != '@' {
			continue
		}
		value := word[1:]
		if prefix > 0 {
			value = word[prefix:]
		}
		path, first, last, valid := MentionRange(value)
		if prefix > 0 {
			if path != "" {
				continue
			}
			path = quoted
		}
		if valid && path != "" {
			result = append(result, FileMention{word, path, first, last})
		}
	}
	return result
}
