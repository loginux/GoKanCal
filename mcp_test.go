package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// 内嵌的 MCP 桥接版本必须和构建脚本里的默认版本一致。
// 这条能挡住最常见的一次疏忽：主程序升了版本，忘了改 mcp/gokancal_mcp.py 里的 SERVER_VERSION，
// 于是设备上发出的桥接文件一装上就被自己的版本门禁拒绝。
func TestMCPVersionMatchesBuildDefault(t *testing.T) {
	raw, err := os.ReadFile("build.sh")
	if err != nil {
		t.Fatalf("读 build.sh 失败：%v", err)
	}
	m := regexp.MustCompile(`VERSION="\$\{VERSION:-([0-9]+\.[0-9]+\.[0-9]+)\}"`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("build.sh 里找不到默认 VERSION，测试需要同步更新")
	}
	want := string(m[1])
	if got := mcpVersion(); got != want {
		t.Fatalf("MCP 版本 %q 与 build.sh 默认版本 %q 不一致，改版本号时两处都要改", got, want)
	}
}

func TestMCPVersionParsed(t *testing.T) {
	if v := mcpVersion(); v == "unknown" || v == "" {
		t.Fatalf("没能从内嵌源码里解析出 SERVER_VERSION：%q", v)
	}
}

func TestMCPServeFiles(t *testing.T) {
	cases := []struct {
		path string
		ct   string
		min  int
	}{
		{"/mcp/gokancal_mcp.py", "text/plain; charset=utf-8", 1000},
		{"/mcp/README.md", "text/plain; charset=utf-8", 500},
		{"/mcp/", "text/plain; charset=utf-8", 100},
		{"/mcp", "text/plain; charset=utf-8", 100},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		mcpServe(rec, httptest.NewRequest(http.MethodGet, c.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s 返回 %d", c.path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != c.ct {
			t.Fatalf("%s Content-Type = %q, want %q", c.path, got, c.ct)
		}
		if rec.Body.Len() < c.min {
			t.Fatalf("%s 内容太短：%d 字节", c.path, rec.Body.Len())
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s 缺少 no-store", c.path)
		}
	}
}

func TestMCPServeInfo(t *testing.T) {
	rec := httptest.NewRecorder()
	mcpServe(rec, httptest.NewRequest(http.MethodGet, "/mcp/info.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("info.json 返回 %d", rec.Code)
	}
	var info struct {
		MCPVersion  string `json:"mcpVersion"`
		AppVersion  string `json:"appVersion"`
		ArchiveSize int    `json:"archiveSize"`
		Files       []struct {
			Name   string `json:"name"`
			Size   int    `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatalf("info.json 不是合法 JSON：%v", err)
	}
	if info.MCPVersion == "" || info.AppVersion == "" {
		t.Fatalf("info.json 缺版本字段：%+v", info)
	}
	if len(info.Files) != 2 {
		t.Fatalf("info.json 文件数 = %d，期望 2", len(info.Files))
	}
	for _, f := range info.Files {
		if f.Size <= 0 || len(f.SHA256) != 64 {
			t.Fatalf("文件条目不完整：%+v", f)
		}
	}
	if info.ArchiveSize <= 0 {
		t.Fatalf("archiveSize 应为正数，实得 %d", info.ArchiveSize)
	}
}

// tar.gz 必须能被解开，且两文件与内嵌内容逐字节一致——否则 agent 下到的包是坏的
func TestMCPArchiveRoundTrip(t *testing.T) {
	rec := httptest.NewRecorder()
	mcpServe(rec, httptest.NewRequest(http.MethodGet, "/mcp/gokancal-mcp.tar.gz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("tar.gz 返回 %d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd == "" {
		t.Fatal("tar.gz 缺少 Content-Disposition")
	}

	gz, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("不是合法 gzip：%v", err)
	}
	tr := tar.NewReader(gz)
	got := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("读 tar 失败：%v", err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("读 %s 内容失败：%v", h.Name, err)
		}
		got[h.Name] = body
	}
	if !bytes.Equal(got["gokancal_mcp.py"], mcpPy) {
		t.Fatal("包里的 gokancal_mcp.py 与内嵌源码不一致")
	}
	if !bytes.Equal(got["README.md"], mcpDoc) {
		t.Fatal("包里的 README.md 与内嵌文档不一致")
	}
}

// 浏览器里点链接应当「下载」而不是把源码当文本展开
func TestMCPServeDownloads(t *testing.T) {
	for _, path := range []string{"/mcp/gokancal_mcp.py", "/mcp/README.md"} {
		rec := httptest.NewRecorder()
		mcpServe(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
			t.Fatalf("%s 的 Content-Disposition = %q，期望 attachment", path, cd)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s 缺少 nosniff", path)
		}
	}
}

func TestMCPServeRejectsWrite(t *testing.T) {
	rec := httptest.NewRecorder()
	mcpServe(rec, httptest.NewRequest(http.MethodPost, "/mcp/gokancal_mcp.py", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应返回 405，实得 %d", rec.Code)
	}
}
