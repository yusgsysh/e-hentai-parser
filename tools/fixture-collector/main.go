package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultFixtureDir = "testdata/fixtures"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

var resolveSite = defaultSite

func printUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: fixture-collector <command> [flags]

Standalone collector for sanitized E-Hentai / ExHentai HTML test fixtures.

Commands:
  auth        Verify that the configured cookie reaches an authenticated /mytags page
  fetch       Fetch, validate, sanitize and store one page as a fixture
  fetch-all   Collect all supported page types for one site
  validate    Validate existing fixtures offline (no network, no cookie)
  list        List fixtures recorded in manifest.json

Run "fixture-collector <command> -h" for command flags.
Cookies come from EHENTAI_COOKIE / EXHENTAI_COOKIE or an owner-only config file.
`)
}

func cookieHint(siteName string) string {
	return fmt.Sprintf("no cookie configured for %s; set %s or add %s_cookie to an owner-only (0600) config file", siteName, siteCookieEnv(siteName), siteName)
}

func parseFlags(fs *flag.FlagSet, args []string) (int, bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, false
		}
		return 2, false
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(fs.Output(), "%s: unexpected argument %q\n", fs.Name(), fs.Arg(0))
		return 2, false
	}
	return 0, true
}

func setupCollector(siteName, configPath string, timeout, delay time.Duration, getenv func(string) string, requireCookie bool) (*collector, SiteInfo, error) {
	site, err := resolveSite(siteName)
	if err != nil {
		return nil, SiteInfo{}, err
	}
	settings, err := loadRuntimeSettings(siteName, configPath, getenv)
	if err != nil {
		return nil, site, err
	}
	if requireCookie && !settings.CookieFound {
		return nil, site, errors.New(cookieHint(siteName))
	}
	sessionCookie := settings.Cookie
	c, err := newCollector(collectorOptions{
		Site:         site,
		CookieHeader: sessionCookie,
		Identifiers:  settings.Identifiers,
		Delay:        delay,
		Timeout:      timeout,
	})
	if err != nil {
		return nil, site, err
	}
	return c, site, nil
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if getenv == nil {
		getenv = os.Getenv
	}
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "auth":
		return commandAuth(args[1:], stdout, stderr, getenv)
	case "fetch":
		return commandFetch(args[1:], stdout, stderr, getenv)
	case "fetch-all":
		return commandFetchAll(args[1:], stdout, stderr, getenv)
	case "validate":
		return commandValidate(args[1:], stdout, stderr)
	case "list":
		return commandList(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "fixture-collector: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func commandAuth(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("auth", flag.ContinueOnError)
	fs.SetOutput(stderr)
	siteName := fs.String("site", "", "site to check: ehentai or exhentai (required)")
	configPath := fs.String("config", "", "path to owner-only cookie config JSON (default: XDG config dir)")
	timeout := fs.Duration("timeout", defaultTimeout, "HTTP request timeout")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: fixture-collector auth -site <ehentai|exhentai> [flags]")
		fmt.Fprintln(fs.Output(), "\nChecks authentication against /mytags. Never prints cookie values.")
		fmt.Fprintln(fs.Output(), "\nFlags:")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if strings.TrimSpace(*siteName) == "" {
		fmt.Fprintln(stderr, "auth: -site is required (ehentai or exhentai)")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "auth: -timeout must be positive")
		return 2
	}
	c, site, err := setupCollector(*siteName, *configPath, *timeout, 0, getenv, true)
	if err != nil {
		fmt.Fprintf(stderr, "auth: %v\n", err)
		return 1
	}
	status, err := c.checkAuth(context.Background())
	if err != nil {
		fmt.Fprintf(stderr, "auth: %v\n", err)
		return 1
	}
	if !status.Authenticated {
		fmt.Fprintf(stdout, "not authenticated: %s\n", status.Reason)
		return 1
	}
	fmt.Fprintf(stdout, "authenticated: %s (%s)\n", site.Name, status.FinalURL)
	return 0
}

func commandFetch(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	siteName := fs.String("site", "", "site: ehentai or exhentai (required)")
	rawType := fs.String("type", "", "page type: gallery-detail, listing, search, gallery-pages, image, torrents, my-tags (required)")
	rawURL := fs.String("url", "", "page URL to fetch (required)")
	outDir := fs.String("out", defaultFixtureDir, "public fixture output directory")
	configPath := fs.String("config", "", "path to owner-only cookie config JSON (default: XDG config dir)")
	timeout := fs.Duration("timeout", defaultTimeout, "HTTP request timeout")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: fixture-collector fetch -site <ehentai|exhentai> -type <type> -url <url> [flags]")
		fmt.Fprintln(fs.Output(), "\nFetches one page, validates HTTP/page features, sanitizes it in memory and only then writes the fixture.")
		fmt.Fprintln(fs.Output(), "\nFlags:")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if strings.TrimSpace(*siteName) == "" || strings.TrimSpace(*rawType) == "" || strings.TrimSpace(*rawURL) == "" {
		fmt.Fprintln(stderr, "fetch: -site, -type and -url are required")
		return 2
	}
	if strings.TrimSpace(*outDir) == "" {
		fmt.Fprintln(stderr, "fetch: -out must not be empty")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "fetch: -timeout must be positive")
		return 2
	}
	typ, err := parsePageType(*rawType)
	if err != nil {
		fmt.Fprintf(stderr, "fetch: %v\n", err)
		return 2
	}
	site, err := resolveSite(*siteName)
	if err != nil {
		fmt.Fprintf(stderr, "fetch: %v\n", err)
		return 2
	}
	if _, err := ValidatePageURL(site, typ, *rawURL); err != nil {
		fmt.Fprintf(stderr, "fetch: invalid URL for type %s: %v\n", typ, err)
		return 2
	}
	requireCookie := *siteName == siteExHentai || typ == pageMyTags
	c, site, err := setupCollector(*siteName, *configPath, *timeout, 0, getenv, requireCookie)
	if err != nil {
		fmt.Fprintf(stderr, "fetch: %v\n", err)
		return 1
	}
	fp, err := c.fetchPage(context.Background(), typ, *rawURL)
	if err != nil {
		fmt.Fprintf(stderr, "fetch refused %s: %v\n", typ, err)
		return 1
	}
	store, err := openFixtureStore(*outDir)
	if err != nil {
		fmt.Fprintf(stderr, "fetch: %v\n", err)
		return 1
	}
	outcome, err := store.storeFixture(fp, site, typ, c.secrets)
	if err != nil {
		fmt.Fprintf(stderr, "fetch refused %s: %v\n", typ, err)
		return 1
	}
	if outcome.Duplicate {
		fmt.Fprintf(stdout, "duplicate %s: %s (id=%s sha256=%s) source recorded\n",
			typ, outcome.Record.File, outcome.Record.ID, outcome.Record.SHA256)
	} else {
		fmt.Fprintf(stdout, "saved %s: %s (id=%s bytes=%d redactions=%d)\n",
			typ, outcome.Record.File, outcome.Record.ID, outcome.Record.Bytes, outcome.Record.Redactions)
	}
	return 0
}

func commandFetchAll(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("fetch-all", flag.ContinueOnError)
	fs.SetOutput(stderr)
	siteName := fs.String("site", "", "site: ehentai or exhentai (required)")
	galleryURL := fs.String("gallery", "", "gallery detail URL (required for gallery-derived page types)")
	searchQuery := fs.String("search", "", "search query for the search page type (required for search)")
	imageURL := fs.String("image-url", "", "explicit image page URL (optional; otherwise discovered from the gallery page)")
	typesCSV := fs.String("types", strings.Join(pageTypeNames(allPageTypes), ","), "comma-separated page types to collect")
	outDir := fs.String("out", defaultFixtureDir, "public fixture output directory")
	configPath := fs.String("config", "", "path to owner-only cookie config JSON (default: XDG config dir)")
	timeout := fs.Duration("timeout", defaultTimeout, "per-request HTTP timeout")
	delay := fs.Duration("delay", 2*time.Second, "minimum delay between requests (at least 1s)")
	concurrency := fs.Int("concurrency", 1, "number of concurrent workers (1 or 2)")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: fixture-collector fetch-all -site <ehentai|exhentai> -gallery <url> -search <query> [flags]")
		fmt.Fprintln(fs.Output(), "\nCollects supported page types with limited concurrency and request spacing.")
		fmt.Fprintln(fs.Output(), "Flags:")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if strings.TrimSpace(*siteName) == "" {
		fmt.Fprintln(stderr, "fetch-all: -site is required (ehentai or exhentai)")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "fetch-all: -timeout must be positive")
		return 2
	}
	if *delay < time.Second {
		fmt.Fprintln(stderr, "fetch-all: -delay must be at least 1s to respect site access limits")
		return 2
	}
	if *concurrency < 1 || *concurrency > 2 {
		fmt.Fprintln(stderr, "fetch-all: -concurrency must be 1 or 2 to keep request concurrency limited")
		return 2
	}
	if strings.TrimSpace(*outDir) == "" {
		fmt.Fprintln(stderr, "fetch-all: -out must not be empty")
		return 2
	}
	site, err := resolveSite(*siteName)
	if err != nil {
		fmt.Fprintf(stderr, "fetch-all: %v\n", err)
		return 2
	}
	types, err := parsePageTypesCSV(*typesCSV)
	if err != nil {
		fmt.Fprintf(stderr, "fetch-all: %v\n", err)
		return 2
	}

	var galleryParsed *url.URL
	if strings.TrimSpace(*galleryURL) != "" {
		galleryParsed, err = ValidatePageURL(site, pageGalleryDetail, *galleryURL)
		if err != nil {
			fmt.Fprintf(stderr, "fetch-all: invalid -gallery URL: %v\n", err)
			return 2
		}
	}
	needsGallery := typeInList(types, pageGalleryDetail) ||
		typeInList(types, pageGalleryPages) ||
		typeInList(types, pageTorrents) ||
		(typeInList(types, pageImage) && strings.TrimSpace(*imageURL) == "")
	if needsGallery && galleryParsed == nil {
		fmt.Fprintln(stderr, "fetch-all: -gallery is required for the selected page types")
		return 2
	}
	if typeInList(types, pageSearch) && strings.TrimSpace(*searchQuery) == "" {
		fmt.Fprintln(stderr, "fetch-all: -search is required for the search page type")
		return 2
	}
	explicitImageURL := strings.TrimSpace(*imageURL)
	if explicitImageURL != "" {
		if _, err := ValidatePageURL(site, pageImage, explicitImageURL); err != nil {
			fmt.Fprintf(stderr, "fetch-all: invalid -image-url: %v\n", err)
			return 2
		}
	}

	requireCookie := *siteName == siteExHentai || typeInList(types, pageMyTags)
	c, site, err := setupCollector(*siteName, *configPath, *timeout, *delay, getenv, requireCookie)
	if err != nil {
		fmt.Fprintf(stderr, "fetch-all: %v\n", err)
		return 1
	}
	store, err := openFixtureStore(*outDir)
	if err != nil {
		fmt.Fprintf(stderr, "fetch-all: %v\n", err)
		return 1
	}

	planned := map[PageType]fetchTask{}
	plan := func(typ PageType, rawURL string) error {
		if _, err := ValidatePageURL(site, typ, rawURL); err != nil {
			return fmt.Errorf("%s URL planning failed: %w", typ, err)
		}
		planned[typ] = fetchTask{typ: typ, rawURL: rawURL}
		return nil
	}
	if galleryParsed != nil {
		if typeInList(types, pageGalleryDetail) {
			if err := plan(pageGalleryDetail, galleryParsed.String()); err != nil {
				fmt.Fprintf(stderr, "fetch-all: %v\n", err)
				return 1
			}
		}
		if typeInList(types, pageGalleryPages) {
			gp := *galleryParsed
			q := gp.Query()
			if !q.Has("p") {
				q.Set("p", "0")
			}
			gp.RawQuery = q.Encode()
			if err := plan(pageGalleryPages, gp.String()); err != nil {
				fmt.Fprintf(stderr, "fetch-all: %v\n", err)
				return 1
			}
		}
		if typeInList(types, pageTorrents) {
			gid, ok := galleryIDFromURL(galleryParsed)
			if !ok {
				fmt.Fprintln(stderr, "fetch-all: cannot derive gallery id for torrents URL")
				return 2
			}
			values := url.Values{"gid": {strconv.FormatInt(gid, 10)}}
			if token, ok := galleryTokenFromURL(galleryParsed); ok {
				values.Set("t", token)
			}
			ref, err := site.BaseURL.Parse("/gallerytorrents.php?" + values.Encode())
			if err != nil {
				fmt.Fprintf(stderr, "fetch-all: build torrents URL: %v\n", err)
				return 1
			}
			if err := plan(pageTorrents, ref.String()); err != nil {
				fmt.Fprintf(stderr, "fetch-all: %v\n", err)
				return 1
			}
		}
	}
	if typeInList(types, pageListing) {
		ref, err := absoluteSiteRef(site, "/")
		if err != nil {
			fmt.Fprintf(stderr, "fetch-all: build listing URL: %v\n", err)
			return 1
		}
		if err := plan(pageListing, ref); err != nil {
			fmt.Fprintf(stderr, "fetch-all: %v\n", err)
			return 1
		}
	}
	if typeInList(types, pageSearch) {
		ref, err := absoluteSiteRef(site, "/?"+url.Values{"f_search": {*searchQuery}}.Encode())
		if err != nil {
			fmt.Fprintf(stderr, "fetch-all: build search URL: %v\n", err)
			return 1
		}
		if err := plan(pageSearch, ref); err != nil {
			fmt.Fprintf(stderr, "fetch-all: %v\n", err)
			return 1
		}
	}
	if typeInList(types, pageMyTags) {
		ref, err := absoluteSiteRef(site, "/mytags")
		if err != nil {
			fmt.Fprintf(stderr, "fetch-all: build my-tags URL: %v\n", err)
			return 1
		}
		if err := plan(pageMyTags, ref); err != nil {
			fmt.Fprintf(stderr, "fetch-all: %v\n", err)
			return 1
		}
	}
	if explicitImageURL != "" && typeInList(types, pageImage) {
		if err := plan(pageImage, explicitImageURL); err != nil {
			fmt.Fprintf(stderr, "fetch-all: %v\n", err)
			return 1
		}
	}

	var tasks []fetchTask
	for _, typ := range allPageTypes {
		if task, ok := planned[typ]; ok {
			tasks = append(tasks, task)
		}
	}
	ctx := context.Background()
	results := executeFetchTasks(ctx, c, store, site, tasks, *concurrency)
	var summary fetchAllSummary
	for _, res := range results {
		s := reportTaskResult(stdout, stderr, res)
		summary.Saved += s.Saved
		summary.Duplicate += s.Duplicate
		summary.Failed += s.Failed
		summary.Skipped += s.Skipped
	}

	if typeInList(types, pageImage) && explicitImageURL == "" {
		var discovered string
		for _, want := range []PageType{pageGalleryPages, pageGalleryDetail} {
			for _, res := range results {
				if res.typ != want || res.err != nil || res.fetched == nil {
					continue
				}
				if candidate, ok := discoverImageURL(site, res.fetched.sanitized); ok {
					discovered = candidate
					break
				}
			}
			if discovered != "" {
				break
			}
		}
		if discovered == "" {
			summary.Failed++
			fmt.Fprintln(stderr, "failed image: could not discover an image page URL from the gallery page; pass -image-url")
		} else {
			res := executeFetchTasks(ctx, c, store, site, []fetchTask{{typ: pageImage, rawURL: discovered}}, 1)
			for _, r := range res {
				s := reportTaskResult(stdout, stderr, r)
				summary.Saved += s.Saved
				summary.Duplicate += s.Duplicate
				summary.Failed += s.Failed
				summary.Skipped += s.Skipped
			}
		}
	}

	fmt.Fprintf(stdout, "fetch-all complete: saved=%d duplicate=%d failed=%d skipped=%d\n",
		summary.Saved, summary.Duplicate, summary.Failed, summary.Skipped)
	if summary.Failed > 0 || summary.Skipped > 0 {
		return 1
	}
	return 0
}

func commandValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", defaultFixtureDir, "fixture directory to validate offline")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: fixture-collector validate [-dir <fixture-dir>]")
		fmt.Fprintln(fs.Output(), "\nValidates manifest metadata, dedup hashes, page features and leak checks entirely offline.")
		fmt.Fprintln(fs.Output(), "\nFlags:")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "validate: -dir must not be empty")
		return 2
	}
	report, err := validateFixtureDirectory(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "validate: %v\n", err)
		return 1
	}
	for _, issue := range report.Issues {
		fmt.Fprintf(stderr, "issue: %s\n", issue)
	}
	if len(report.Issues) > 0 {
		fmt.Fprintf(stdout, "validation failed: %d fixture(s), %d issue(s)\n", report.Fixtures, len(report.Issues))
		return 1
	}
	fmt.Fprintf(stdout, "validation passed: %d fixture(s)\n", report.Fixtures)
	return 0
}

func commandList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", defaultFixtureDir, "fixture directory containing manifest.json")
	asJSON := fs.Bool("json", false, "print the manifest as JSON")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "Usage: fixture-collector list [-dir <fixture-dir>] [-json]")
		fmt.Fprintln(fs.Output(), "\nLists fixtures recorded in manifest.json.")
		fmt.Fprintln(fs.Output(), "\nFlags:")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if strings.TrimSpace(*dir) == "" {
		fmt.Fprintln(stderr, "list: -dir must not be empty")
		return 2
	}
	if err := listFixtures(*dir, *asJSON, stdout); err != nil {
		fmt.Fprintf(stderr, "list: %v\n", err)
		return 1
	}
	return 0
}

func pageTypeNames(types []PageType) []string {
	out := make([]string, len(types))
	for i, t := range types {
		out[i] = string(t)
	}
	return out
}
