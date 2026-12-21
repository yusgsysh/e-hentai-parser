package ehentai

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const clientTorrentInfoHTML = `<!DOCTYPE html><html><head></head><body>
<div id="torrentinfo">
<table id="ett">
<tr><td>Posted</td><td>2026-10-02 06:30</td><td>Seeds</td><td>9</td></tr>
<tr><td>Uploader</td><td>someone</td><td>DLers</td><td>5</td></tr>
<tr><td>Size</td><td>42.13 MiB</td><td>Completes</td><td>12</td></tr>
</table>
<div id="etd"> A comment. </div>
<a href="https://exhentai.org/torrent/1/personal.torrent">Personalized Torrent</a>
<a href="https://exhentai.org/torrent/1/redistributable.torrent">Redistributable Torrent</a>
</div>
</body></html>`

func TestClientGetTorrentInfo(t *testing.T) {
	var (
		gotMethod string
		gotPath   string
		gotQuery  url.Values
		gotForm   url.Values
		gotCT     string
		gotCookie string
	)
	client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.Query()
		gotCT = r.Header.Get("Content-Type")
		_ = r.ParseForm()
		gotForm = r.PostForm
		if c, err := r.Cookie("ipb_member_id"); err == nil {
			gotCookie = c.Value
		}
		writeHTML(w, []byte(clientTorrentInfoHTML))
	}, func(cfg *Config) {
		cfg.Cookie = "ipb_member_id=12345; ipb_pass_hash=abcdef"
	})

	info, err := client.GetTorrentInfo(context.Background(), srv.URL+"/g/4421563/c8bd98b792/", " 123 ")
	if err != nil {
		t.Fatalf("GetTorrentInfo: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/gallerytorrents.php" {
		t.Fatalf("request = %s %s", gotMethod, gotPath)
	}
	if gotQuery.Get("gid") != "4421563" || gotQuery.Get("t") != "c8bd98b792" {
		t.Fatalf("query = %v, want gid and t", gotQuery)
	}
	if !strings.HasPrefix(gotCT, "application/x-www-form-urlencoded") {
		t.Fatalf("Content-Type = %q", gotCT)
	}
	if gotForm.Get("gtid") != "123" || gotForm.Get("torrent_info") != "Information" {
		t.Fatalf("form = %v", gotForm)
	}
	if gotCookie != "12345" {
		t.Fatalf("cookie = %q, want 12345", gotCookie)
	}
	if info == nil {
		t.Fatal("GetTorrentInfo returned nil info")
	}
	if info.Info.Posted != "2026-10-02 06:30" || info.Info.Seeds != 9 ||
		info.Info.Uploader != "someone" || info.Info.Dlers != 5 ||
		info.Info.Size != "42.13 MiB" || info.Info.Completes != 12 {
		t.Errorf("info = %+v", info.Info)
	}
	if info.Info.Comments != "A comment." || !info.Info.Personalized {
		t.Errorf("comments/personalized = %+v", info.Info)
	}
	if info.PersonalizedURL == "" || info.RedistributableURL == "" {
		t.Errorf("urls = %+v", info)
	}

	// Relative gallery URLs resolve against the client origin.
	if _, err := client.GetTorrentInfo(context.Background(), "/g/4421563/c8bd98b792/", "123"); err != nil {
		t.Fatalf("relative GetTorrentInfo: %v", err)
	}
}

func TestClientGetTorrentInfoValidation(t *testing.T) {
	var requests atomic.Int32
	client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		writeHTML(w, []byte(clientTorrentInfoHTML))
	}, nil)

	if _, err := client.GetTorrentInfo(context.Background(), srv.URL+"/not-a-gallery", "123"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("bad gallery URL err = %v, want ErrInvalidURL", err)
	}
	for _, gtid := range []string{"", "   ", "abc/def", "abc def", strings.Repeat("1", 65)} {
		if _, err := client.GetTorrentInfo(context.Background(), srv.URL+"/g/1/tok/", gtid); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("gtid %q err = %v, want ErrInvalidArgument", gtid, err)
		}
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("requests = %d, want 0", got)
	}
}

func TestClientGetTorrentInfoRetriesFormPOST(t *testing.T) {
	var attempts atomic.Int32
	var gotForm url.Values
	client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		_ = r.ParseForm()
		gotForm = r.PostForm
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		writeHTML(w, []byte(clientTorrentInfoHTML))
	}, func(cfg *Config) {
		cfg.MaxRetries = 1
		cfg.RetryDelay = time.Millisecond
	})

	if _, err := client.GetTorrentInfo(context.Background(), srv.URL+"/g/1/tok/", "123"); err != nil {
		t.Fatalf("GetTorrentInfo: %v", err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 2", got)
	}
	if gotForm.Get("gtid") != "123" || gotForm.Get("torrent_info") != "Information" {
		t.Fatalf("replayed form = %v", gotForm)
	}
}

func TestClientGetTorrentInfoErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		checkError func(error) bool
	}{
		{
			name:   "permission denied",
			status: http.StatusForbidden,
			body:   "forbidden",
			checkError: func(err error) bool {
				var statusErr *HTTPStatusError
				return errors.Is(err, ErrPermissionDenied) &&
					errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusForbidden
			},
		},
		{
			name:   "sad panda",
			status: http.StatusOK,
			body:   `<html><head></head><body></body></html>`,
			checkError: func(err error) bool {
				return errors.Is(err, ErrSessionExpired)
			},
		},
		{
			name:   "ip banned",
			status: http.StatusOK,
			body:   `<html><body>This IP address has been temporarily banned</body></html>`,
			checkError: func(err error) bool {
				return errors.Is(err, ErrIPBanned)
			},
		},
		{
			name:   "unexpected page",
			status: http.StatusOK,
			body:   `<html><body>hello world</body></html>`,
			checkError: func(err error) bool {
				return errors.Is(err, ErrUnexpectedPage)
			},
		},
		{
			name:   "empty response",
			status: http.StatusOK,
			body:   "",
			checkError: func(err error) bool {
				return errors.Is(err, ErrSessionExpired)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
				if tt.status != http.StatusOK {
					w.WriteHeader(tt.status)
				}
				_, _ = w.Write([]byte(tt.body))
			}, nil)

			_, err := client.GetTorrentInfo(context.Background(), srv.URL+"/g/1/tok/", "123")
			if err == nil {
				t.Fatal("GetTorrentInfo succeeded, want error")
			}
			if !tt.checkError(err) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
