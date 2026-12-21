package ehentai

import "github.com/yusgsysh/e-hentai-parser/htmlscan"

func newTestScanner(data []byte) *htmlscan.Scanner { return htmlscan.New(data) }
