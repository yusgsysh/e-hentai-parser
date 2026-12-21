package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const maxCookieBytes = 8192

// localConfig is the optional local configuration file. The file must be
// readable only by the owner (no group/other permission bits, not a symlink).
// Cookie values are never logged or copied to fixtures.
type localConfig struct {
	EHentaiCookie      string   `json:"ehentai_cookie"`
	ExHentaiCookie     string   `json:"exhentai_cookie"`
	AccountIdentifiers []string `json:"account_identifiers"`
}

type runtimeSettings struct {
	Cookie        string
	CookieSource  string
	CookieFound   bool
	Identifiers   []string
	ConfigPath    string
	ConfigPresent bool
}

func defaultConfigPath(getenv func(string) string) (string, error) {
	if dir := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); dir != "" {
		return filepath.Join(dir, "e-hentai-fixture-collector", "config.json"), nil
	}
	home := strings.TrimSpace(getenv("HOME"))
	if home == "" {
		return "", errors.New("cannot determine config path: HOME is not set")
	}
	return filepath.Join(home, ".config", "e-hentai-fixture-collector", "config.json"), nil
}

// loadRuntimeSettings resolves the cookie for site and optional account
// identifiers used for redaction. Environment variables take precedence over
// the config file. The config file is only opened after its permissions are
// verified.
func loadRuntimeSettings(siteName, explicitConfig string, getenv func(string) string) (runtimeSettings, error) {
	var out runtimeSettings
	if siteName != siteEHentai && siteName != siteExHentai {
		return out, fmt.Errorf("unknown site %q", siteName)
	}

	configPath := strings.TrimSpace(explicitConfig)
	explicit := configPath != ""
	if !explicit {
		p, err := defaultConfigPath(getenv)
		if err != nil && strings.TrimSpace(getenv(siteCookieEnv(siteName))) == "" {
			return out, err
		}
		configPath = p
	}
	out.ConfigPath = configPath

	var cfg localConfig
	if configPath != "" {
		loaded, found, err := readLocalConfig(configPath)
		if err != nil {
			return out, err
		}
		if !found {
			if explicit {
				return out, fmt.Errorf("config file %s does not exist", configPath)
			}
		} else {
			cfg = loaded
			out.ConfigPresent = true
		}
	}

	out.Identifiers = normalizeIdentifiers(cfg.AccountIdentifiers)

	envName := siteCookieEnv(siteName)
	if raw := strings.TrimSpace(getenv(envName)); raw != "" {
		cookie, err := validateCookie(raw)
		if err != nil {
			return out, fmt.Errorf("%s: %w", envName, err)
		}
		out.Cookie = cookie
		out.CookieSource = "env " + envName
		out.CookieFound = true
		return out, nil
	}

	var configCookie string
	if cfg.EHentaiCookie != "" || cfg.ExHentaiCookie != "" {
		if siteName == siteExHentai {
			configCookie = strings.TrimSpace(cfg.ExHentaiCookie)
		} else {
			configCookie = strings.TrimSpace(cfg.EHentaiCookie)
		}
	}
	if configCookie != "" {
		cookie, err := validateCookie(configCookie)
		if err != nil {
			return out, fmt.Errorf("config %s: %w", configPath, err)
		}
		out.Cookie = cookie
		out.CookieSource = "config " + configPath
		out.CookieFound = true
	}
	return out, nil
}

func readLocalConfig(path string) (localConfig, bool, error) {
	var cfg localConfig
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, false, nil
		}
		return cfg, false, fmt.Errorf("stat config %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return cfg, false, fmt.Errorf("config %s must not be a symlink", path)
	}
	if !info.Mode().IsRegular() {
		return cfg, false, fmt.Errorf("config %s must be a regular file", path)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return cfg, false, fmt.Errorf("config %s permissions %04o are too open; restrict to owner-only (chmod 600)", path, perm)
	}
	if info.Size() > 64*1024 {
		return cfg, false, fmt.Errorf("config %s is too large", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return cfg, false, fmt.Errorf("open config %s: %w", path, err)
	}
	defer f.Close()
	// Re-check the opened file's mode to avoid trusting a path swapped after Lstat.
	if fi, err := f.Stat(); err != nil {
		return cfg, false, fmt.Errorf("stat open config %s: %w", path, err)
	} else if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return cfg, false, fmt.Errorf("config %s permissions changed while reading; restrict to owner-only (chmod 600)", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, 64*1024+1))
	if err != nil {
		return cfg, false, fmt.Errorf("read config %s: %w", path, err)
	}
	if len(data) > 64*1024 {
		return cfg, false, fmt.Errorf("config %s is too large", path)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, false, fmt.Errorf("parse config %s: %w", path, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return cfg, false, fmt.Errorf("parse config %s: unexpected trailing data", path)
	}
	return cfg, true, nil
}

func normalizeIdentifiers(raw []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func validateCookie(raw string) (string, error) {
	cookie := strings.TrimSpace(raw)
	if cookie == "" {
		return "", errors.New("cookie is empty")
	}
	if len(cookie) > maxCookieBytes {
		return "", fmt.Errorf("cookie is too long (max %d bytes)", maxCookieBytes)
	}
	if strings.ContainsAny(cookie, "\r\n\x00") {
		return "", errors.New("cookie contains a forbidden newline or NUL byte")
	}
	if err := validateCookiePairs(cookie); err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodGet, "https://example.invalid/", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cookie", cookie)
	cookies := req.Cookies()
	if len(cookies) == 0 {
		return "", errors.New("cookie must contain at least one name=value pair")
	}
	for _, c := range cookies {
		if strings.TrimSpace(c.Name) == "" {
			return "", errors.New("cookie contains an empty name")
		}
	}
	return cookie, nil
}

func validateCookiePairs(cookie string) error {
	pairs := 0
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, _, ok := strings.Cut(part, "=")
		if !ok || strings.TrimSpace(name) == "" {
			return errors.New("cookie must contain only name=value pairs separated by ';'")
		}
		pairs++
	}
	if pairs == 0 {
		return errors.New("cookie must contain at least one name=value pair")
	}
	return nil
}

// cookieSecretValues returns every non-empty cookie value so the sanitizer
// can guarantee none of them survive in a fixture. Values shorter than four
// bytes cannot be redacted safely without corrupting unrelated HTML, so they
// are reported as an error and the page is refused.
func cookieSecretValues(cookie string) ([]string, error) {
	if cookie == "" {
		return nil, nil
	}
	if _, err := validateCookie(cookie); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, "https://example.invalid/", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", cookie)
	cookies := req.Cookies()
	if len(cookies) == 0 {
		return nil, errors.New("cookie contains no parsable name=value pairs")
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range cookies {
		v := c.Value
		if v == "" {
			continue
		}
		if len(v) < 4 {
			return nil, fmt.Errorf("cookie %q has a value shorter than 4 bytes; cannot redact reliably so the page will be refused", c.Name)
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out, nil
}
