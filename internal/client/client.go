// Package client talks to the kooper8 admin API with a personal access
// token, and keeps the CLI's settings.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// UserAgent is sent with every request; the command sets it to
// "kooper8-cli/<version>".
var UserAgent = "kooper8-cli"

// Config is where the API is and how to authenticate to it.
type Config struct {
	URL    string `json:"url"`    // the API's base URL, e.g. https://kooper8.example.com/api
	Token  string `json:"token"`  // an op8p_ personal or op8g_ agent token
	Tenant string `json:"tenant"` // optional: the token's own tenant
}

// Env reads the setting KOOPER8_<name>.
func Env(name string) string { return os.Getenv("KOOPER8_" + name) }

// ConfigPath is $KOOPER8_CONFIG, or kooper8/config.json in the user's config
// directory (~/.config, $XDG_CONFIG_HOME, ~/Library/Application Support).
func ConfigPath() (string, error) {
	if p := Env("CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "kooper8", "config.json"), nil
}

// Load reads the saved config, then KOOPER8_URL, KOOPER8_TOKEN and
// KOOPER8_TENANT over it.
func Load() (Config, error) {
	var c Config
	if p, err := ConfigPath(); err == nil {
		if b, err := os.ReadFile(p); err == nil {
			if err := json.Unmarshal(b, &c); err != nil {
				return c, fmt.Errorf("%s: %w", p, err)
			}
		}
	}
	if v := Env("URL"); v != "" {
		c.URL = v
	}
	if v := Env("TOKEN"); v != "" {
		c.Token = v
	}
	if v := Env("TENANT"); v != "" {
		c.Tenant = v
	}
	return c, nil
}

// Save writes the config readable by its owner only: it holds a token.
func Save(c Config) (string, error) {
	p, err := ConfigPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return "", err
	}
	return p, os.Rename(tmp, p)
}

// CheckURL refuses plain http except to this machine: the token would
// travel in the clear.
func CheckURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("the URL must be http(s)://host[/path], e.g. https://kooper8.example.com/api")
	}
	if u.Scheme == "http" {
		h := u.Hostname()
		if h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return "", errors.New("use https: the token would be sent in the clear (http is allowed only to localhost)")
		}
	}
	return u.String(), nil
}

// Client is the admin API as one person, through their token.
type Client struct {
	Config
	HTTP *http.Client
	// caller is the program driving this client, such as an MCP client
	// ("claude-code/2.1"), sent as X-Kooper8-Client for the audit log.
	caller atomic.Pointer[string]
}

// SetCaller names the program driving this client (see X-Kooper8-Client).
// It is bounded and stripped to printable ASCII: it is the caller's claim,
// recorded as such, never trusted.
func (c *Client) SetCaller(name string) {
	b := make([]byte, 0, len(name))
	for i := 0; i < len(name) && len(b) < 100; i++ {
		if ch := name[i]; ch >= 0x20 && ch < 0x7f {
			b = append(b, ch)
		}
	}
	s := string(b)
	c.caller.Store(&s)
}

func New(c Config) (*Client, error) {
	if c.URL == "" {
		return nil, errors.New("not logged in: run kooper8 login --url URL --token TOKEN (or set KOOPER8_URL and KOOPER8_TOKEN)")
	}
	u, err := CheckURL(c.URL)
	if err != nil {
		return nil, err
	}
	c.URL = u
	return &Client{Config: c, HTTP: &http.Client{Timeout: 60 * time.Second}}, nil
}

// APIError is an answer other than 2xx.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status) }

// Do sends body (JSON, if not nil) and decodes the answer into out (if
// not nil).
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.Tenant != "" {
		req.Header.Set("X-Kooper8-Tenant", c.Tenant)
	}
	req.Header.Set("User-Agent", UserAgent)
	if v := c.caller.Load(); v != nil && *v != "" {
		req.Header.Set("X-Kooper8-Client", *v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(b))
		}
		if e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		return &APIError{Status: resp.StatusCode, Message: e.Error}
	}
	if out == nil || len(b) == 0 {
		return nil
	}
	if raw, ok := out.(*json.RawMessage); ok {
		*raw = append((*raw)[:0], b...)
		return nil
	}
	return json.Unmarshal(b, out)
}

// Get is Do for a GET.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodGet, path, nil, out)
}

// Seg escapes one path segment.
func Seg(s string) string { return url.PathEscape(s) }
