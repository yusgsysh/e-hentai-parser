package ehentai

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
)

func requestCookieValues(raw string) map[string][]string {
	values := make(map[string][]string)
	req := &http.Request{Header: http.Header{"Cookie": []string{raw}}}
	for _, c := range req.Cookies() {
		values[c.Name] = append(values[c.Name], c.Value)
	}
	return values
}

func TestLayoutCookiePinned(t *testing.T) {
	var headers []string
	client, _, base := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		headers = append(headers, r.Header.Get("Cookie"))
		if len(headers) == 1 {
			http.SetCookie(w, &http.Cookie{Name: "sl", Value: "dm_1", Path: "/"})
		}
		w.WriteHeader(http.StatusOK)
	}, func(cfg *Config) {
		cfg.Cookie = "ipb_member_id=123; sl=caller; igneous=abc"
	})

	for i := 0; i < 2; i++ {
		req, err := http.NewRequest(http.MethodGet, base.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.http.Do(req)
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		resp.Body.Close()
	}

	for i, header := range headers {
		cookies := requestCookieValues(header)
		if got := cookies[layoutCookieName]; len(got) != 1 || got[0] != layoutCookieValue {
			t.Fatalf("request %d sl = %v, want [%q] (header %q)", i, got, layoutCookieValue, header)
		}
		if got := cookies["ipb_member_id"]; len(got) != 1 || got[0] != "123" {
			t.Fatalf("request %d ipb_member_id = %v (header %q)", i, got, header)
		}
		if got := cookies["igneous"]; len(got) != 1 || got[0] != "abc" {
			t.Fatalf("request %d igneous = %v (header %q)", i, got, header)
		}
		if strings.Count(header, "sl=") != 1 {
			t.Fatalf("request %d duplicated sl cookie: %q", i, header)
		}
	}
}

func TestLayoutCookiePinnedWithExternalJar(t *testing.T) {
	var got string
	client, _, base := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Cookie")
		w.WriteHeader(http.StatusOK)
	}, nil)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(base, []*http.Cookie{
		{Name: "sl", Value: "dm_1", Path: "/"},
		{Name: "k", Value: "v", Path: "/"},
	})
	client.http.Jar = &layoutPinnedJar{next: jar}
	client.http.Jar.SetCookies(base, []*http.Cookie{{Name: "sl", Value: "dm_1", Path: "/"}})

	req, err := http.NewRequest(http.MethodGet, base.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	cookies := requestCookieValues(got)
	if v := cookies[layoutCookieName]; len(v) != 1 || v[0] != layoutCookieValue {
		t.Fatalf("sl = %v in %q", v, got)
	}
	if v := cookies["k"]; len(v) != 1 || v[0] != "v" {
		t.Fatalf("k = %v in %q", v, got)
	}
}

func TestLayoutPinnedJarNilNext(t *testing.T) {
	u, err := url.Parse("https://exhentai.org/")
	if err != nil {
		t.Fatal(err)
	}
	jar := &layoutPinnedJar{}
	jar.SetCookies(u, []*http.Cookie{{Name: "sl", Value: "other"}})
	cookies := jar.Cookies(u)
	if len(cookies) != 1 || cookies[0].Name != layoutCookieName || cookies[0].Value != layoutCookieValue {
		t.Fatalf("cookies = %v", cookies)
	}
}
