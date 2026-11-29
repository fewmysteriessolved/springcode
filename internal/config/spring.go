package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tailscale/hujson"
)

// Spring holds springcode-only settings.
type Spring struct {
	SidebarSections []string
	SidebarMinWidth int
	StatusbarHidden bool
}

// DefaultSpringPath is ~/.config/springcode/springcode.jsonc.
func DefaultSpringPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "springcode", "springcode.jsonc")
}

// LoadSpring reads path; a missing file yields defaults.
func LoadSpring(path string) (Spring, error) {
	s := Spring{SidebarSections: []string{"logo", "session", "model", "context", "files"}, SidebarMinWidth: 100}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	std, err := hujson.Standardize(b)
	if err != nil {
		return s, syntaxError(path, err)
	}
	var raw struct {
		Sidebar struct {
			Sections []string `json:"sections"`
			MinWidth *int     `json:"minWidth"`
		} `json:"sidebar"`
		Statusbar struct {
			Hidden bool `json:"hidden"`
		} `json:"statusbar"`
	}
	if err := json.Unmarshal(std, &raw); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if raw.Sidebar.Sections != nil {
		s.SidebarSections = raw.Sidebar.Sections
	}
	if raw.Sidebar.MinWidth != nil {
		s.SidebarMinWidth = *raw.Sidebar.MinWidth
	}
	s.StatusbarHidden = raw.Statusbar.Hidden
	return s, nil
}
