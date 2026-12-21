package main

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
)

type fetchTask struct {
	typ    PageType
	rawURL string
}

type taskResult struct {
	typ      PageType
	rawURL   string
	outcome  storeOutcome
	err      error
	skipped  bool
	skipText string
	fetched  *fetchedPage
}

type fetchAllSummary struct {
	Saved     int
	Duplicate int
	Failed    int
	Skipped   int
}

func executeFetchTasks(ctx context.Context, c *collector, store *fixtureStore, site SiteInfo, tasks []fetchTask, concurrency int) []taskResult {
	if len(tasks) == 0 {
		return nil
	}
	if concurrency < 1 {
		concurrency = 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	taskCh := make(chan fetchTask, len(tasks))
	for _, t := range tasks {
		taskCh <- t
	}
	close(taskCh)
	resultCh := make(chan taskResult, len(tasks))

	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range taskCh {
				if ctx.Err() != nil {
					resultCh <- taskResult{
						typ: task.typ, rawURL: task.rawURL, skipped: true,
						skipText: "cancelled after a site-wide failure (auth, ban, challenge or rate limit)",
					}
					continue
				}
				fp, err := c.fetchPage(ctx, task.typ, task.rawURL)
				var outcome storeOutcome
				if err == nil {
					outcome, err = store.storeFixture(fp, site, task.typ, c.secrets)
				}
				if err != nil && fatalKind(errorKind(err)) {
					cancel()
				}
				resultCh <- taskResult{
					typ: task.typ, rawURL: task.rawURL, outcome: outcome, err: err, fetched: fp,
				}
			}
		}()
	}
	wg.Wait()
	close(resultCh)
	var results []taskResult
	for res := range resultCh {
		results = append(results, res)
	}
	typeRank := map[PageType]int{}
	for i, typ := range allPageTypes {
		typeRank[typ] = i
	}
	sort.SliceStable(results, func(i, j int) bool {
		return typeRank[results[i].typ] < typeRank[results[j].typ]
	})
	return results
}

func reportTaskResult(stdout, stderr io.Writer, res taskResult) fetchAllSummary {
	var sum fetchAllSummary
	switch {
	case res.skipped:
		sum.Skipped++
		fmt.Fprintf(stderr, "skipped %s: %s\n", res.typ, res.skipText)
	case res.err != nil:
		sum.Failed++
		fmt.Fprintf(stderr, "failed %s: %v\n", res.typ, res.err)
	case res.outcome.Duplicate:
		sum.Duplicate++
		fmt.Fprintf(stdout, "duplicate %s: %s (id=%s sha256=%s) source recorded\n",
			res.typ, res.outcome.Record.File, res.outcome.Record.ID, res.outcome.Record.SHA256)
	default:
		sum.Saved++
		fmt.Fprintf(stdout, "saved %s: %s (id=%s bytes=%d redactions=%d)\n",
			res.typ, res.outcome.Record.File, res.outcome.Record.ID,
			res.outcome.Record.Bytes, res.outcome.Record.Redactions)
	}
	return sum
}

var hrefRe = regexp.MustCompile(`(?i)\bhref\s*=\s*["']([^"']+)["']`)

// discoverImageURL extracts the first same-site image page link from a
// sanitized gallery document so fetch-all can collect an Image fixture
// without a separate URL flag.
func discoverImageURL(site SiteInfo, data []byte) (string, bool) {
	for _, m := range hrefRe.FindAllSubmatch(data, -1) {
		raw := strings.TrimSpace(html.UnescapeString(string(m[1])))
		ref, err := url.Parse(raw)
		if err != nil {
			continue
		}
		absolute := site.BaseURL.ResolveReference(ref)
		if !strings.EqualFold(absolute.Scheme, site.BaseURL.Scheme) ||
			!strings.EqualFold(absolute.Host, site.BaseURL.Host) ||
			absolute.User != nil {
			continue
		}
		if !imagePathRe.MatchString(absolute.Path) {
			continue
		}
		absolute.Fragment = ""
		if _, err := ValidatePageURL(site, pageImage, absolute.String()); err != nil {
			continue
		}
		return absolute.String(), true
	}
	return "", false
}

func typeInList(types []PageType, want PageType) bool {
	for _, t := range types {
		if t == want {
			return true
		}
	}
	return false
}

func absoluteSiteRef(site SiteInfo, ref string) (string, error) {
	r, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	return site.BaseURL.ResolveReference(r).String(), nil
}
