package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, path string, mode os.FileMode, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRuntimeSettingsConfigAndEnvPrecedence(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "e-hentai-fixture-collector", "config.json")
	content := `{
  "ehentai_cookie": "ipb_member_id=ehentai-member; ipb_pass_hash=ehentai-hash-value",
  "exhentai_cookie": "ipb_member_id=exhentai-member; ipb_pass_hash=exhentai-hash-value",
  "account_identifiers": ["ExampleAccount", " ExampleAccount ", ""]
}`
	writeConfig(t, cfgPath, 0o600, content)

	getenv := func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return tmp
		}
		return ""
	}
	settings, err := loadRuntimeSettings(siteExHentai, "", getenv)
	if err != nil {
		t.Fatalf("loadRuntimeSettings: %v", err)
	}
	cookie := settings.Cookie
	if !settings.CookieFound || !strings.Contains(cookie, "exhentai-member") {
		t.Errorf("cookie not loaded from config: %+v", settings)
	}
	if settings.CookieSource != "config "+cfgPath {
		t.Errorf("source = %q", settings.CookieSource)
	}
	if len(settings.Identifiers) != 1 || settings.Identifiers[0] != "ExampleAccount" {
		t.Errorf("identifiers = %v", settings.Identifiers)
	}
	if !settings.ConfigPresent {
		t.Error("ConfigPresent = false")
	}

	// Environment cookie takes precedence over the config file.
	envGetenv := func(key string) string {
		switch key {
		case "XDG_CONFIG_HOME":
			return tmp
		case "EXHENTAI_COOKIE":
			return "ipb_member_id=env-member; ipb_pass_hash=env-hash-value"
		}
		return ""
	}
	envSettings, err := loadRuntimeSettings(siteExHentai, "", envGetenv)
	if err != nil {
		t.Fatalf("loadRuntimeSettings env: %v", err)
	}
	if !strings.Contains(envSettings.Cookie, "env-member") || envSettings.CookieSource != "env EXHENTAI_COOKIE" {
		t.Errorf("env cookie not preferred: %+v", envSettings)
	}
}

func TestLoadRuntimeSettingsRejectsUnsafeConfigPermissions(t *testing.T) {
	content := `{"exhentai_cookie":"ipb_member_id=member; ipb_pass_hash=hash-value"}`
	cases := []struct {
		name    string
		mode    os.FileMode
		symlink bool
		want    string
	}{
		{"group readable", 0o640, false, "too open"},
		{"world readable", 0o644, false, "too open"},
		{"owner only ok", 0o400, false, ""},
		{"symlink", 0o600, true, "symlink"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			target := filepath.Join(tmp, "config.json")
			path := target
			if tc.symlink {
				real := filepath.Join(tmp, "real.json")
				writeConfig(t, real, 0o600, content)
				if err := os.Symlink(real, target); err != nil {
					t.Fatal(err)
				}
			} else {
				writeConfig(t, target, tc.mode, content)
			}
			getenv := func(string) string { return "" }
			_, err := loadRuntimeSettings(siteExHentai, path, getenv)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestLoadRuntimeSettingsMissingAndMalformedConfig(t *testing.T) {
	getenv := func(string) string { return "" }
	if _, err := loadRuntimeSettings(siteEHentai, filepath.Join(t.TempDir(), "missing.json"), getenv); err == nil {
		t.Fatal("explicit missing config should error")
	}
	// Default missing config is fine when only public fetching is needed.
	tmp := t.TempDir()
	settings, err := loadRuntimeSettings(siteEHentai, "", func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return tmp
		}
		return ""
	})
	if err != nil {
		t.Fatalf("missing default config should not error: %v", err)
	}
	if settings.CookieFound {
		t.Error("CookieFound = true without config or env")
	}

	for _, content := range []string{`{"unknown_field": 1}`, `{"exhentai_cookie":"a=b"} trailing`, `{`} {
		path := filepath.Join(t.TempDir(), "config.json")
		writeConfig(t, path, 0o600, content)
		if _, err := loadRuntimeSettings(siteExHentai, path, getenv); err == nil {
			t.Errorf("malformed config %q was accepted", content)
		}
	}
}

func TestValidateCookieAndSecrets(t *testing.T) {
	bad := []string{
		"",
		"no-equals-sign",
		"name=value\r\nX-Injected: yes",
		"name=value\nnext=1",
		strings.Repeat("a", maxCookieBytes+1),
	}
	for _, raw := range bad {
		if _, err := validateCookie(raw); err == nil {
			t.Errorf("validateCookie accepted %q", raw)
		}
	}
	good, err := validateCookie("ipb_member_id=123456; ipb_pass_hash=abcdef0123456789")
	if err != nil {
		t.Fatalf("validateCookie good: %v", err)
	}
	secrets, err := cookieSecretValues(good)
	if err != nil {
		t.Fatalf("cookieSecretValues: %v", err)
	}
	if len(secrets) != 2 {
		t.Fatalf("secrets = %v, want 2 values", secrets)
	}
	if _, err := cookieSecretValues("ipb_member_id=123"); err == nil || !strings.Contains(err.Error(), "shorter than 4") {
		t.Errorf("short value error = %v, want short-value refusal", err)
	}
}
