package mcp

import (
	"net/url"
	"strings"
	"testing"
)

// download_link 生成的 URL 必须带 file_id：DownloadFileHandler 先读这个查询参数，
// 缺了直接 400 "file_id is required"，票据不会替代它。
func TestDownloadStreamURLCarriesFileID(t *testing.T) {
	const (
		base   = "https://pfm.example.com"
		fileID = "01a23aba-fb14-76cd-b0f5-5fa097a3a4c3"
		ticket = "v1.eyJmIjoiMDEiLCJ1IjoidSIsInAiOiJkb3dubG9hZCIsImUiOjF9.c2ln"
	)

	raw := downloadStreamURL(base, fileID, ticket)
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url 解析失败: %v, raw=%s", err, raw)
	}
	if got, want := parsed.Path, "/api/file/stream/download"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	if got := parsed.Query().Get("file_id"); got != fileID {
		t.Fatalf("file_id = %q, want %q（缺了它下载只会 400）", got, fileID)
	}
	if got := parsed.Query().Get("ticket"); got != ticket {
		t.Fatalf("ticket = %q, want 原样保留", got)
	}
}

// file_id / ticket 都必须 URL 转义：票据里带 "." 与 "-"，文件名类 id 可能带空格。
func TestDownloadStreamURLEscapesParams(t *testing.T) {
	raw := downloadStreamURL("https://pfm.example.com/", "id with space&x=1", "t/2+3")
	if strings.Contains(raw, "id with space") {
		t.Fatalf("file_id 未转义: %s", raw)
	}
	if strings.Contains(raw, "t/2+3") {
		t.Fatalf("ticket 未转义: %s", raw)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url 解析失败: %v", err)
	}
	if got := parsed.Query().Get("file_id"); got != "id with space&x=1" {
		t.Fatalf("file_id 回解 = %q", got)
	}
	if got := parsed.Query().Get("ticket"); got != "t/2+3" {
		t.Fatalf("ticket 回解 = %q", got)
	}
}
