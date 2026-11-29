// Package greet builds greetings.
package greet

import "strings"

// Greeting returns a friendly greeting for name.
func Greeting(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "world"
	}
	return "Hello " + name + "!"
}
