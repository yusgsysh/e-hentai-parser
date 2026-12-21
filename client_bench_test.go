package ehentai

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

type staticRoundTripper struct {
	body []byte
}

func (rt staticRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     http.Header{"Content-Type": []string{"text/html; charset=UTF-8"}},
		Body:       io.NopCloser(bytes.NewReader(rt.body)),
		Request:    req,
	}, nil
}

// BenchmarkClientGetGallery measures HTTP setup, response limiting and parser
// dispatch in the Client layer with an in-memory RoundTripper (no network).
func BenchmarkClientGetGallery(b *testing.B) {
	manifest, err := os.ReadFile(filepath.Join("testdata", "fixtures", "manifest.json"))
	if err != nil {
		if os.IsNotExist(err) {
			b.Skip("real HTML fixtures are not present (run tools/fixture-collector to generate them locally)")
		}
		b.Fatal(err)
	}
	var m struct {
		Fixtures []struct {
			File     string `json:"file"`
			PageType string `json:"page_type"`
		} `json:"fixtures"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		b.Fatal(err)
	}
	dataFile := ""
	for _, rec := range m.Fixtures {
		if rec.PageType == "gallery-detail" {
			dataFile = rec.File
			break
		}
	}
	if dataFile == "" {
		b.Skip("no gallery-detail fixture in local testdata")
	}
	data, err := os.ReadFile(filepath.Join("testdata", "fixtures", dataFile))
	if err != nil {
		b.Fatal(err)
	}
	base, _ := url.Parse("https://e-hentai.org")
	client, err := NewClient(Config{
		Site:            SiteEHentai,
		BaseURL:         base,
		Transport:       staticRoundTripper{body: data},
		RequestInterval: -1,
		MaxRetries:      -1,
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		detail, err := client.GetGallery(ctx, "/g/1/tok/")
		if err != nil || detail.Title == "" {
			b.Fatalf("detail=%+v err=%v", detail, err)
		}
	}
}
