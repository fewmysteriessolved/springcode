// Package update finds and installs newer springcode releases.
package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	checkTimeout   = 10 * time.Second
	installTimeout = 10 * time.Minute
)

// Variables so tests can use a local server.
var (
	repoURL = "https://github.com/fewmysteriessolved/springcode"
	rawURL  = "https://raw.githubusercontent.com/fewmysteriessolved/springcode"
)

var release = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

// newer reports whether release tag a is newer than b.
func newer(a, b string) bool {
	x, y := release.FindStringSubmatch(a), release.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

// Check returns the tag of the latest release if it is newer than current,
// else "".
func Check(ctx context.Context, current string) (string, error) {
	if !release.MatchString(current) {
		return "", fmt.Errorf("this build (%s) is not a release, so it can't be compared", current)
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, repoURL+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	// The tag is in the redirect, as in install.sh: no API call, no rate limit.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	_, tag, _ := strings.Cut(resp.Header.Get("Location"), "/tag/")
	if !release.MatchString(tag) {
		return "", fmt.Errorf("no latest release found (HTTP %d)", resp.StatusCode)
	}
	if newer(tag, current) {
		return tag, nil
	}
	return "", nil
}

// Install replaces the running binary with release tag.
func Install(ctx context.Context, tag string) error {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	return install(ctx, tag, exe)
}

// install runs the release's own install.sh, which checks the download's
// SHA-256 and swaps the binary by a rename.
func install(ctx context.Context, tag, exe string) error {
	if !release.MatchString(tag) {
		return fmt.Errorf("not a release: %q", tag)
	}
	if filepath.Base(exe) != "spring" {
		return fmt.Errorf("%s is not named spring; install the release by hand", exe)
	}
	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	script, err := fetch(ctx, rawURL+"/"+tag+"/install.sh")
	if err != nil {
		return fmt.Errorf("install.sh: %w", err)
	}
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Stdin = bytes.NewReader(script)
	cmd.Env = append(os.Environ(), "SPRING_VERSION="+tag, "SPRING_INSTALL_DIR="+filepath.Dir(exe))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if s := strings.TrimSpace(stderr.String()); s != "" {
			return errors.New(s)
		}
		return err
	}
	return nil
}

func fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}
