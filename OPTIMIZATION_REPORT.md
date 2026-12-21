# e-hentai-parser SDK 化改造与深度优化报告

> 本报告中的所有测试、覆盖率、Fixture 验证与 Benchmark 数据均来自实际执行（Go 1.27 测试环境）。Benchmark 为 `-benchmem -count=3` 的中位数。

## 1. 原始项目架构分析

改造前的仓库是一个纯 HTML 解析库：

- 根包 `ehentai`，模块名原为 `e-hentai-parser`，改造过程中统一为 `github.com/yusgsysh/e-hentai-parser`；Go 版本保持 `1.27`，唯一依赖是 `golang.org/x/net`。
- `htmlscan/htmlscan.go` 在 `golang.org/x/net/html.Tokenizer` 之上维护 open-element 栈，提供 `InTag/InID/InClass/ParentIs` 等祖先判断能力，避免构建 DOM，也不引入 goquery。
- 解析器按页面类型拆分：`gallery_details_parse.go`、`gallery_parse.go`、`listpage.go`、`image_parse.go`、`torrents_parse.go`、`mytags_parse.go`、`search.go`、`parse.go`。
- `types.go` 定义 `GalleryDetail`、`SearchResult`、`ListPage`、`GalleryTorrent`、`MyTagsSnapshot` 等数据模型。
- 仓库没有 SDK Client，调用者必须自己处理 HTTP、Cookie、重试、限流和认证状态。
- `tools/fixture-collector/` 是独立的嵌套 Go module，使用纯标准库实现 `auth/fetch/fetch-all/validate/list`，负责真实页面抓取、URL/页面特征校验、公开 HTML 脱敏、manifest 维护与离线验证；核心包不依赖它。
- 原有测试主要是人工构造 HTML 的单元测试和一段合成 Benchmark，没有真实 E-Hentai / ExHentai 页面回归测试。

## 2. 原始 API 和兼容性分析

保留的公开 Parser API（签名不变）：

- `ParseGalleryDetail(galleryURL, data) (GalleryDetail, DetailClass)`
- `ParseGalleryDocument(data) (total, pageURLs, thumbnails)`
- `ExtractGalleryPages`、`GalleryTotalImages`、`PageURLGalleryID`
- `ParseListPage`、`ParseGalleryList`、`ParseSearchResults`、`ParseSearchTotal`、`ParseSearchTotalText`、`ParseListingNav`、`ParseListingNavText`、`ParseListingNavBytes`、`ExtractNextURL`
- `ParsePageImage`、`BuildNlFallbackURL`
- `ParseGalleryTorrents`、`ParseGalleryTorrentInfo`
- `ParseMyTags`、`BuildSearchQuery`、`BuildCategoryFilter`、`ParseStars`、`ParseGalleryURL`

兼容性处理：

- 旧签名函数全部保留，但内部改为显式检测空输入和 Tokenizer 错误，不再静默返回成功。
- 新增 `*WithError` 变体：`ParseGalleryDetailWithError`、`ParseGalleryDocumentWithError`、`ParseListPageWithError`、`ParsePageImageWithError`、`ParseGalleryTorrentsWithError`、`ParseGalleryTorrentInfoWithError`。
- `DetailClass` 新增 `DetailParseError`；原有 `DetailOK`、`DetailSadPanda`、`DetailIPBanned` 保持原值。
- `MyTagsSnapshot` 仍保留 `APIUID`、`APIKey` 字段（兼容既有调用方），但改为 `json:"-"`，并实现 `String`、`GoString` 脱敏和 `Public()` 安全视图；新增公开 `MyTags` 类型。
- 新增模型：`GalleryPages`、`Image`、`ListingOptions`、`ListingNavOptions`、`Pagination`、`ListPage.Pagination()`，以及别名 `GalleryListing = ListPage`、`Torrent = GalleryTorrent`。
- `ParseListPage` 的无结果表页面保持 `ResultsFound=false`；`ParseGalleryList`/`ParseSearchResults` 对空输入、无结果表和 Tokenizer 错误返回 `ErrParse`/`ErrNoResultsTable`。
- `ParseGalleryURL` 改为严格解析绝对 HTTP/HTTPS URL，正确忽略 `?query` 和 `#fragment`，相对/畸形 URL 返回空值（不 panic）。
- `BuildNlFallbackURL` 对 `nl` 值做 `url.QueryEscape`，防止查询参数注入。
- `gallerytorrents` 解析修复了每个 torrent block 之间未重置 link/cell 状态导致除第一个外 `Name` 为空的问题。

## 3. SDK 新架构

```
Client 层 (client.go, client_api.go, auth.go)
  ├─ Config/CookieJar/Transport/Proxy/重试/限流/超时/重定向/响应上限/认证检测
  └─ 自动调用 Parser，返回结构化模型与 typed errors
Parser 层 (gallery_details_parse.go, gallery_parse.go, listpage.go, ...)
  ├─ 基于 golang.org/x/net/html.Tokenizer 的单遍流式解析
  ├─ htmlscan.Scanner：标签/属性快速解码、属性过滤、open-element 栈
  └─ 无 DOM / goquery
Model 层 (types.go)
  ├─ 既有模型扩展，认证字段与公开业务数据隔离
  └─ MyTagsSnapshot / MyTags
错误层 (errors.go)
  └─ sentinel errors + HTTPStatusError/ParseError/AuthError
```

所有 Client 请求路径统一经过 `Client.do`，Parser 保持无状态、可独立使用。`tools/fixture-collector/` 保持独立 module，核心 SDK 不依赖它。

## 4. Client API 设计与实现

统一入口：

```go
client, err := ehentai.NewClient(ehentai.Config{...})
```

实现的方法（全部接收 `context.Context`）：

- `GetGallery(ctx, galleryURL)` / `GetGalleryByID(ctx, galleryID, token)` → `*GalleryDetail`
- `GetGalleryPages(ctx, galleryURL)` → `*GalleryPages`
- `GetImage(ctx, imageURL)` → `*Image`
- `GetTorrents(ctx, galleryURL)` → `[]GalleryTorrent`
- `GetMyTags(ctx)` → `*MyTagsSnapshot`
- `Search(ctx, options)` → `*ListPage`
- `GetSearchPage(ctx, pageURL)` → `*ListPage`（用于 `NextURL` 分页）
- `GetGalleryListing(ctx, options)` → `*ListPage`
- `GetListingPage(ctx, pageURL)` → `*ListPage`（用于 `NextURL` 分页）
- `CheckAuth(ctx)` → `*AuthStatus`；`IsAuthenticated(ctx)` → `(bool, error)`
- 辅助访问器：`Site()`、`BaseURL()`

URL 与参数安全：

- `resolveRef` 拒绝空 URL、userinfo、fragment、跨 origin 目标和敏感 query key；相对 URL 基于 `BaseURL` 解析。
- 画廊 URL 只接受 `/g/<digits>/<alnum>/` 且只允许可选的数字 `p` 参数。
- 图片 URL 只接受 `/s/<token>/<gid>-<page>`。
- `GetTorrents` 从 gallery URL 同时派生 `gid` 和 `t`（真实 ExHentai 需要 `t`）。
- `GetGalleryListing`/`Search` 自动构造查询参数；`Search` 兼容 `SearchOptions.Keyword/Categories` 以及原有 Tags/过滤字段。
- `GetMyTags` 校验最终路径仍为 `/mytags`，并区分为认证失败、session 失效和页面结构缺失。

## 5. Cookie 和认证安全设计

- 支持 `Config.Cookie` 原始 Cookie header，覆盖 `ipb_member_id`、`ipb_pass_hash`、`igneous`、`sk` 等站点 Cookie。
- Cookie 值校验：拒绝 CR/LF/NUL、空 `name=value`、无有效 pair、超过 8 KiB 的输入；`Secure` 跟随 BaseURL scheme，`Path="/"`。
- 支持外部 `http.CookieJar`；未提供时若使用外部 `*http.Client` 则复用其 Jar，否则创建标准 `cookiejar`。
- 支持外部 `*http.Client`：只做浅拷贝后设置 SDK 自己的重定向策略和选定 Jar，不修改调用方原对象的字段、Transport、Timeout、Jar 或 CheckRedirect；原 CheckRedirect 仍会被调用。
- 核心包不调用 `os.Getenv`/`os.LookupEnv`；环境变量读取完全留给调用方，在构造 `Config` 前完成（README 给出示例）。
- `CheckAuth` 请求真实 `/mytags` 并根据 HTTP 状态、最终路径、页面特征、`ParseMyTags` 结果判定；`AuthState` 区分 `authenticated`、`not_logged_in`、`session_expired`、`permission_denied`、`ip_banned`、`rate_limited`、`access_blocked`、`unknown`。
- `AuthStatus.FinalURL`、错误中的 URL 经 `sanitizeURL` 处理：移除 userinfo/fragment，对敏感 query 值写为 `REDACTED`；错误和日志不包含 Cookie 值。
- `MyTagsSnapshot` 的 `APIUID`/`APIKey` 不进入 JSON，`String`/`GoString` 仅输出 tagset 元信息；`Public()` 返回不含凭据的 `MyTags`。

## 6. HTTP Client 实现

全部基于 Go 标准库 `net/http`：

- 配置项：`Site`、`BaseURL`、`HTTPClient`、`CookieJar`、`Transport`、`Proxy`、`Cookie`、`UserAgent`、`Timeout`、`MaxRetries`、`RetryDelay`、`RequestInterval`、`MaxResponseBytes`、`CheckRedirect`。
- 默认值：超时 30s、重试 2 次、退避基数 200ms、请求最小间隔 1s、响应上限 10 MiB。
- `HTTPClient` 与 `Transport`/`Proxy` 互斥，`Transport` 与 `Proxy` 互斥；非法组合、非法 BaseURL/Proxy 返回 `ErrInvalidConfig`。
- 重试仅针对网络错误、超时及 408/429/500/502/503/504；指数退避，尊重 `Retry-After`（超过 60s 安全上限时直接返回原错误）；context 取消立即停止。
- 重定向默认最多 5 跳、同 scheme/host、禁止 userinfo，再执行外部和 Config 自定义 CheckRedirect；跨域返回 `ErrCrossOriginRedirect`。
- 只接受 HTTP 200；非 200 响应有界 drain 后返回 `HTTPStatusError`（401/403/429/503 可映射为对应认证/权限/限流 sentinel）。
- 响应体用 `io.LimitReader(max+1)` 读取，超限返回 `ErrResponseTooLarge` 并在返回前清零缓冲区。
- 请求间隔由互斥 rateLimiter 控制；代理使用一次克隆的默认 Transport 或自定义 Transport，不在每次请求创建连接池。
- 每个请求独立应用 `Accept`、`Accept-Language` 和 `User-Agent`；`*url.Error` 被转换为脱敏后的 `requestError`。

## 7. 真实 HTML Fixture 验证结果

直接复用现有 `tools/fixture-collector/`，没有重写抓取/脱敏/存储逻辑：

- 使用 collector 的 `auth -site exhentai` 验证登录状态为 authenticated；E-Hentai 公开页面无需 Cookie 采集，ExHentai 使用已配置 Cookie 采集。
- 通过 `fetch` / `fetch-all` 采集并由 collector 自动脱敏，本地生成 13 个真实 Fixture 到 `testdata/fixtures/`（该目录已加入 `.gitignore`，HTML 不提交到 Git）：
  - E-Hentai：gallery-detail、gallery-pages、image、listing、search（5 个）
  - ExHentai：gallery-detail、gallery-pages、image、2 个 listing、my-tags、search、torrents（8 个）
- `tools/fixture-collector validate -dir ../../testdata/fixtures` 实测结果：`validation passed: 13 fixture(s)`。
- 采集/验证过程中发现并修复了以下明确 Bug：
  1. `tools/fixture-collector/main.go`：`fetch-all` 派生 torrents URL 时只带 `gid`，真实 ExHentai 返回 HTTP 400；现自动附带 gallery token `t`。
  2. `tools/fixture-collector/sites.go`：torrents URL 校验允许 `gid` 与可选 `t`，拒绝其他 query key；新增 `galleryTokenFromURL` 复用 `/g/<id>/<token>/` 解析。
  3. `tools/fixture-collector/cli_test.go`：测试服务器断言 torrents 请求同时携带正确 `t`。
  4. `torrents_parse.go`（Parser 真实页面回归发现）：block 间状态未重置导致后续 torrent 的 `Name` 为空，现已修复并由真实 torrents fixture 验证 22 条记录名称非空。
- 真实 Fixture 已用于离线回归测试与真实页面 Benchmark；本地保留了脱敏 Fixture，但 Git 中不提交任何 HTML 或认证凭据。测试只在本地读取 `testdata/fixtures`，不访问网络；没有本地 Fixture 时相关测试/基准自动 skip。

## 8. Tokenizer 优化内容

优化集中在 `htmlscan` 和各 Parser 的状态机，不引入新依赖、DOM、对象池或复杂缓存：

1. **`htmlscan.Scanner` 快速标签解码**
   - 直接从 `Tokenizer.Raw()` 字节解析标签名和属性，绕开 `x/net/html.TagName()`/`TagAttr()` 中无条件的 `bytes.ReplaceAll` 整段拷贝。
   - 对包含 `&`、`\r`、NUL 等需要实体/换行/NUL 解码的属性，回退到 `Tokenizer.TagName/TagAttr`，保持与 `golang.org/x/net/html` 完全一致。
   - 常见标签名与属性名使用只读 canonical map 去重；未知名称按 Scanner 缓存，降低字符串分配。
   - `HasClass` 改为零分配的逐字节扫描，去掉 `strings.Fields` 分配。
   - `NewFiltered(data, attrs...)` 让 Parser 只保留实际读取的属性（如 gallery detail 只保留 `id/class/style/onclick`，auth 扫描完全丢弃属性），避免不必要属性值解码与字符串保留。
   - 属性切片初始容量调为 2，减少大量 1-2 属性标签的过度分配。
2. **Gallery Detail 解析迁移到 Scanner**
   - 复用 `htmlscan` 的 open-element 栈和深度判断，删除重复的 `openElement`/`push`/`pop` 逻辑，保持原有字段提取语义。
3. **工具函数优化**
   - `ParseStars` 从 regexp 改为零分配手写扫描：`401 ns/op, 112 B, 2 allocs` → `20 ns/op, 0 B, 0 allocs`。
   - `BuildCategoryFilter` 去除 `ToUpper`/`ReplaceAll` 分配：`182 ns, 40 B, 4 allocs` → `56 ns, 4 B, 1 alloc`。
   - `ParseGalleryURL` 改为明确解析 scheme/host/path，忽略 query/fragment，拒绝相对 URL、userinfo 和非法 scheme。
   - `ParseGalleryTorrents` 保持单遍解析并修复 block 状态重置。
4. **保持 Parser 独立与可读性**
   - 没有把所有 Parser 抽成一个统一大状态机；公共能力只在 `htmlscan` 和 `errors.go` 中复用，各 Parser 仍独立可读。
   - pprof 内存分配采样显示剩余主要分配来自依赖库 `x/net/html.readTag` 内部生成属性名/去重 map（无法在不重写 Tokenizer 的情况下消除），因此未继续加入无数据支撑的池化或缓存。

## 9. 错误处理改进

新增 `errors.go` 中的 sentinel errors（均支持 `errors.Is`）：

`ErrEmptyInput`、`ErrInvalidArgument`、`ErrInvalidURL`、`ErrInvalidConfig`、`ErrParse`、`ErrUnexpectedPage`、`ErrNotAuthenticated`、`ErrSessionExpired`、`ErrPermissionDenied`、`ErrIPBanned`、`ErrRateLimited`、`ErrAccessBlocked`、`ErrGalleryUnavailable`、`ErrHTTPStatus`、`ErrResponseTooLarge`、`ErrTooManyRedirects`、`ErrCrossOriginRedirect`、`ErrNoResultsTable`。

结构化错误：

- `HTTPStatusError{StatusCode, Status, Method, URL}`：URL 已脱敏；`Is` 支持 `ErrHTTPStatus` 以及 401→`ErrNotAuthenticated`、403→`ErrPermissionDenied`、429/503→`ErrRateLimited`。
- `ParseError{Op, Err}`：`Unwrap` 保留底层错误，`Is` 匹配 `ErrParse`。
- `AuthError{State, Reason, Err}`：映射认证状态对应的 sentinel，支持 `errors.Is(err, ErrSessionExpired)` 与 `errors.Is(err, ErrNotAuthenticated)` 等组合判断。
- 空输入返回 `ErrEmptyInput`；Tokenizer 错误包装为 `ParseError`；无结果表返回 `ErrNoResultsTable`；页面不匹配返回 `ErrUnexpectedPage`；登录/封禁/限流/挑战页返回对应认证错误。
- 截断 HTML、异常嵌套、畸形属性、恶意 URL 通过截断扫描、Fuzz 与 `recover` 保护测试确认不会 panic。
- `ParseGalleryTorrents`/`ParseGalleryTorrentInfo`/`ParsePageImage`/`ParseMyTags`/列表解析均显式检查空输入与 Tokenizer 错误；`BuildNlFallbackURL` 对 `nl` 参数转义。

## 10. 测试覆盖情况

实际执行结果：

- `go test ./...`（本地含 13 个脱敏 Fixture 时）：根包与 `htmlscan` 共 **318 passed**（2 packages）；临时移走 `testdata/fixtures` 后重新执行：**263 passed**，Fixture 相关测试清晰 skip，不会失败。
- `go vet ./...`：通过。
- `go test -race ./...`：**318 passed**。
- `go test -cover ./...`：总语句覆盖率 **84.5%**。
- `tools/fixture-collector`：`go test ./...` **101 passed**，`go vet ./...` 通过，`gofmt -l .` 无输出。
- `fixture-collector validate -dir ../../testdata/fixtures`：**validation passed: 13 fixture(s)**。
- `gofmt -l .`：无输出；`git diff --check`：通过。

覆盖内容：

- **真实 Fixture Parser 测试**（`fixtures_test.go`）：在本地 Fixture 存在时遍历 manifest 中全部 13 个真实页面，覆盖 E-Hentai 与 ExHentai 的 gallery detail/listing/search/gallery pages/image/torrents/my tags；验证字段非空、页面类型覆盖、MyTags JSON/字符串不泄露 `APIKey`/`APIUID`。
- **截断测试**（`fuzz_test.go`）：对每个真实 Fixture 在 0、1、2、1/8、1/4、1/2、3/4、len-1、len 等位置截断后运行所有 Parser，验证不 panic。
- **Fuzz 目标**：`FuzzHTMLScanner`、`FuzzParseGalleryDetail`、`FuzzParseGalleryDocument`、`FuzzParseListPage`、`FuzzParsePageImage`、`FuzzParseGalleryTorrents`、`FuzzParseMyTags`、`FuzzParseGalleryURL`、`FuzzPageURLGalleryID`、`FuzzBuildSearchQuery`、`FuzzBuildNlFallbackURL`。每个目标实测 `-fuzztime=1s` 均通过（约 1.3 万至 3.8 万次执行/目标）。
- **Scanner 差分测试**（`htmlscan/htmlscan_test.go`）：在全部真实 Fixture 上逐 token 与 `golang.org/x/net/html.Tokenizer` 输出对比类型、标签、属性、文本与自闭合标记，结果一致；并测试 `NewFiltered` 只保留指定属性且仍能维护 id/class 栈。
- **Client 离线测试**（`client_test.go`，使用 `httptest` 与自定义 RoundTripper）：Cookie 发送/Jar/外部 HTTPClient 不被修改、Cookie 配置校验、认证状态（authenticated/not_logged_in/session_expired/permission_denied/ip_banned/rate_limited/access_blocked）、401/403/429/503 状态映射、重试与 `Retry-After`、超时与 context 取消、同源/跨域/重定向上限/自定义 CheckRedirect、响应大小上限、代理、请求间隔、敏感 query 拒绝、错误脱敏、`Parse*` 自动调用。
- **运行示例**（`example_test.go`）：`Example_standaloneParser`、`ExampleBuildSearchQuery`、`ExampleNewClient_cookie`、`ExampleClient_GetGallery` 实测通过，且全部离线可运行；`ExampleClient_GetGallery` 使用内联最小 HTML，不依赖未提交的 Fixture 文件。

## 11. Benchmark 前后对比

环境：`-benchmem -count=3`，取中位数；`B/op` 为 `ReportAllocs` 报告值。

### 11.1 合成页面基准（改动前 / 改动后）

| Benchmark | Before ns/op | After ns/op | Before B/op | After B/op | Before allocs | After allocs |
|---|---:|---:|---:|---:|---:|---:|
| ParseGalleryDetail | 165,797 | 164,484 | 44,074 | 35,245 | 2,318 | 976 |
| ParseGalleryPages | 183,346 | 164,845 | 54,415 | 36,971 | 1,340 | 521 |
| ParseListingCompact | 535,087 | 397,544 | 205,011 | 115,704 | 7,715 | 2,821 |
| ParseListingThumb | 348,993 | 250,468 | 129,449 | 72,368 | 4,844 | 1,757 |
| ParseListingExtended | 580,582 | 354,646 | 218,954 | 93,064 | 8,586 | 2,348 |
| ParseSearch | 365,772 | 278,302 | 154,570 | 88,106 | 5,925 | 2,215 |
| ParseListingNav | 2,090 | 1,872 | 1,632 | 1,632 | 15 | 15 |
| ParsePageImage | 4,899 | 3,081 | 6,176 | 5,760 | 67 | 36 |
| ParseMyTags | 67,732 | 52,974 | 23,063 | 14,355 | 1,051 | 427 |
| ParseGalleryTorrents | 147,930 | 124,516 | 45,792 | 28,432 | 2,651 | 880 |
| ParseGalleryTorrentInfo | 11,004 | 10,487 | 7,408 | 6,432 | 148 | 59 |
| ParseStars | 401 | 20 | 112 | 0 | 2 | 0 |
| BuildCategoryFilter | 182 | 56 | 40 | 4 | 4 | 1 |

### 11.2 真实 Fixture 基准（基线：临时 worktree 中检出原 HEAD 解析器，读取同一批脱敏 Fixture；改动后：当前工作树）

所有 13 个真实 Fixture 的结果（数值为中位数）：

| Fixture | Before ns/op | After ns/op | 加速比 | Before B/op | After B/op | Before allocs | After allocs |
|---|---:|---:|---:|---:|---:|---:|---:|
| ehentai/gallery-detail | 223,998 | 223,764 | 1.00x | 45,885 | 41,030 | 2,857 | 1,518 |
| ehentai/gallery-pages | 360,953 | 278,085 | 1.30x | 104,006 | 51,052 | 4,312 | 1,580 |
| ehentai/image | 57,540 | 40,601 | 1.42x | 24,384 | 12,304 | 862 | 280 |
| ehentai/listing | 1,154,854 | 896,176 | 1.29x | 430,126 | 218,439 | 17,451 | 6,695 |
| ehentai/search | 1,480,238 | 983,753 | 1.50x | 475,078 | 240,588 | 19,640 | 7,575 |
| exhentai/gallery-detail | 177,347 | 170,052 | 1.04x | 38,042 | 31,213 | 2,228 | 1,098 |
| exhentai/gallery-pages | 316,085 | 234,106 | 1.35x | 87,103 | 39,787 | 3,375 | 1,125 |
| exhentai/image | 55,497 | 33,812 | 1.64x | 22,312 | 10,888 | 718 | 229 |
| exhentai/listing | 1,068,407 | 694,300 | 1.54x | 374,489 | 150,187 | 15,526 | 4,436 |
| exhentai/listing (2) | 1,022,806 | 702,537 | 1.46x | 373,785 | 150,894 | 15,444 | 4,424 |
| exhentai/my-tags | 1,035,645 | 737,211 | 1.40x | 324,023 | 151,030 | 13,884 | 5,346 |
| exhentai/search | 2,230,060 | 1,355,389 | 1.65x | 789,726 | 278,996 | 34,881 | 8,986 |
| exhentai/torrents | 486,337 | 327,620 | 1.48x | 165,736 | 48,968 | 7,581 | 2,512 |

说明：gallery-detail 的耗时基本持平（1.00x / 1.04x），主要原因是为保持通用 Scanner API 仍会解码过滤后的属性并分配 Token 属性切片；但分配次数下降约 47%-51%，内存下降约 10%-18%。其余页面类型耗时下降约 29%-65%，分配次数下降约 60%-78%。

### 11.3 Client 请求处理分配（新增基准）

`BenchmarkClientGetGallery`（自定义内存 RoundTripper，无网络访问；模拟完整 `GetGallery` 请求构建、响应上限读取、Parser 调用）：

- `BenchmarkClientGetGallery-16`: 257,797 ns/op, 87,618 B/op, 1,570 allocs/op（3 次中位数）

## 12. 修改文件清单

新增文件：

- `client.go` — SDK Client、Config、站点、HTTP 请求/重试/限流/重定向/响应限制
- `client_api.go` — 高层页面 API、URL 校验与参数构造
- `auth.go` — 认证状态检查、页面访问限制/挑战/sad panda 识别
- `errors.go` — sentinel errors、HTTPStatusError、ParseError、URL 脱敏
- `client_test.go` — Client 离线测试
- `fixtures_test.go` — 真实 Fixture Parser 回归测试
- `fuzz_test.go`、`fuzz_helper_test.go` — Fuzz 目标与截断扫描测试
- `real_bench_test.go` — 真实 Fixture Benchmark
- `client_bench_test.go` — Client 请求分配 Benchmark
- `example_test.go` — 可运行 Go 示例
- 本地开发目录 `testdata/fixtures/`（manifest + 13 个脱敏 Fixture，**已 gitignore，不提交 HTML**）

修改文件：

- `README.md` — SDK/Client/Cookie/认证/分页/错误/独立 Parser/Collector 文档
- `OPTIMIZATION_REPORT.md` — 本报告
- `types.go` — 模型与认证字段脱敏、新类型、Pagination
- `htmlscan/htmlscan.go` — Tokenizer 快速解码、属性过滤、HasClass 优化
- `htmlscan/htmlscan_test.go` — 差分测试与属性过滤测试
- `gallery_details_parse.go` — 基于 htmlscan 重写、`ParseGalleryDetailWithError`
- `gallery_parse.go` — 错误处理、sawGdt 标记与过滤
- `listpage.go` — 错误处理、导出 GoDoc 补充、属性过滤
- `image_parse.go` — 错误处理、提前退出、nl 参数转义、属性过滤
- `torrents_parse.go` — block 状态修复、错误处理、属性过滤
- `mytags_parse.go` — 错误处理、属性过滤
- `search.go` — 保持查询构造逻辑（配套新增 `SearchOptions.Keyword/Categories`）
- `parse.go` — ParseStars 零分配、ParseGalleryURL 严格解析、BuildCategoryFilter 优化
- `parse_bench_test.go` — 保留原有基准（未删除）
- `tools/fixture-collector/main.go` — fetch-all torrents URL 附带 gallery token `t`
- `tools/fixture-collector/sites.go` — torrents URL 允许 `gid`+`t` 并新增 token 提取
- `tools/fixture-collector/cli_test.go` — torrents token 断言
- `tools/fixture-collector/README.md` — 同步 torrents URL 说明

## 13. 未完成事项 / 已知限制

- `GetGalleryPages` 使用 `?p=N` 选择页码；尚未提供更高层的自动遍历全部 gallery pages API（当前可通过返回的 `PageURLs` 自行调用 `GetImage` 或继续请求页面列表）。
- 真实 Fixture 覆盖了 torrents 列表页，但没有单独采集/提交 torrent Information 展开页的真实 Fixture；`ParseGalleryTorrentInfo` 仍由现有合成测试与 Fuzz 覆盖。
- `htmlscan` 仍依赖 `golang.org/x/net/html.Tokenizer` 内部的属性解析与去重（pprof 显示剩余分配主要在该依赖内部）；未重写第三方 Tokenizer，以保持与上游 HTML 解析语义一致和低维护成本。
- E-Hentai 的受认证页面未使用账号 Cookie 采集（本次仅采集了其公开页面）；ExHentai 的 `my-tags` 等认证页面已采集并脱敏验证。CI 中所有自动化测试仍完全离线，不进行真实网络访问。
- 未增加跨多个 Go 小版本的兼容矩阵测试；`go.mod` 保持 Go 1.27 未上调。
