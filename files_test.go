package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"indexer/internal/files"
)

func TestLocalFileLifecycle(t *testing.T) {
	client := newTestClient(t)
	assertStatus := func(response *http.Response, body string, status int) {
		t.Helper()
		if response.StatusCode != status {
			t.Fatalf("got %d, want %d: %s", response.StatusCode, status, body)
		}
	}
	request := func(method, route, name, json string, status int) string {
		t.Helper()
		query := url.Values{"path": {name}}
		response, body := client.request(t, method, "/api/files"+route+"?"+query.Encode(), json)
		assertStatus(response, body, status)
		return body
	}
	request("GET", "", ".", "", 401)
	response, body := client.request(t, "POST", "/api/auth/register", `{"username":"owner","password":"file-test","confirmPassword":"file-test"}`)
	assertStatus(response, body, 200)

	upload := func(status int, entries ...[2]string) {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, entry := range entries {
			if err := form.WriteField(entry[0], entry[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/api/files/upload?path=%E7%9B%B8%E5%86%8C", &body)
		req.Header.Set("X-Requested-With", "Indexer")
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.AddCookie(client.cookie)
		resp, err := client.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		assertStatus(resp, string(data), status)
	}

	request("POST", "/directories", ".", `{"name":"相册"}`, 201)
	large := strings.Repeat("data", 750000)
	upload(201,
		[2]string{"dir:备份/空目录", ""},
		[2]string{"file:备份/" + url.PathEscape("照片 #1.txt"), large},
		[2]string{"file:note.txt", "hello"},
	)
	upload(409, [2]string{"file:new.txt", "new"}, [2]string{"file:note.txt", "replacement"})
	if _, err := os.Stat(filepath.Join(client.filesDir, "相册", "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("conflicting upload published a file: %v", err)
	}
	if got := request("GET", "/download", "相册/note.txt", "", 200); got != "hello" {
		t.Fatal("original file contents changed")
	}

	var entries []files.Entry
	body = request("GET", "", "相册", "", 200)
	if err := json.Unmarshal([]byte(body), &entries); err != nil || len(entries) != 2 ||
		entries[0].Name != "备份" || !entries[0].Directory || entries[1].Name != "note.txt" || entries[1].Size != 5 {
		t.Fatalf("unexpected directory listing: %s", body)
	}
	request("PATCH", "", "相册/备份", `{"name":"整理"}`, 204)
	request("PATCH", "", "相册/note.txt", `{"name":"笔记.txt"}`, 204)
	response, body = client.request(t, "GET", "/api/files/download?"+url.Values{"path": {"相册/整理"}}.Encode(), "")
	assertStatus(response, body, 200)
	disposition, parameters, err := mime.ParseMediaType(response.Header.Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || parameters["filename"] != "整理.zip" {
		t.Fatalf("unexpected attachment headers: %v", response.Header)
	}
	archive, err := zip.NewReader(strings.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	empty, err := archive.Open("整理/空目录")
	if err != nil {
		t.Fatal(err)
	}
	empty.Close()
	file, err := archive.Open("整理/照片 #1.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if data, err := io.ReadAll(file); err != nil || string(data) != large {
		t.Fatalf("unexpected archived content: %d bytes, %v", len(data), err)
	}
	request("DELETE", "", "相册/笔记.txt", "", 204)
	request("DELETE", "", "相册", "", 204)
	request("GET", "", "相册", "", 404)
	request("DELETE", "", ".", "", 400)
}

func TestLocalFileListingOmitsLinks(t *testing.T) {
	client := newTestClient(t)
	response, _ := client.request(t, "POST", "/api/auth/register", `{"username":"owner","password":"file-test","confirmPassword":"file-test"}`)
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	if err := os.WriteFile(filepath.Join(client.filesDir, "original.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("original.txt", filepath.Join(client.filesDir, "link.txt")); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	response, body := client.request(t, "GET", "/api/files", "")
	if response.StatusCode != 200 || strings.Contains(body, "link.txt") || !strings.Contains(body, "original.txt") {
		t.Fatalf("unexpected listing: %d %s", response.StatusCode, body)
	}
}

func TestLocalFilePreview(t *testing.T) {
	client := newTestClient(t)
	video := []byte("0123456789")
	for name, data := range map[string][]byte{"Clip.MP4": video, "notes.txt": []byte("notes")} {
		if err := os.WriteFile(filepath.Join(client.filesDir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	preview := func(name, byteRange string, status int) (*http.Response, string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/files/preview?"+url.Values{"path": {name}}.Encode(), nil)
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		if client.cookie != nil {
			req.AddCookie(client.cookie)
		}
		resp, err := client.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			t.Fatalf("got %d, want %d: %s", resp.StatusCode, status, body)
		}
		return resp, string(body)
	}
	preview("Clip.MP4", "", 401)
	response, _ := client.request(t, "POST", "/api/auth/register", `{"username":"owner","password":"preview-test","confirmPassword":"preview-test"}`)
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	response, body := preview("Clip.MP4", "", 200)
	if body != string(video) || response.Header.Get("Content-Type") != "video/mp4" ||
		response.Header.Get("Content-Disposition") != "inline" || response.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("unexpected preview: %v, %q", response.Header, body)
	}
	response, body = preview("Clip.MP4", "bytes=2-5", 206)
	if body != "2345" || response.Header.Get("Content-Range") != "bytes 2-5/10" {
		t.Fatalf("unexpected partial preview: %v, %q", response.Header, body)
	}
	response, _ = preview("Clip.MP4", "bytes=20-", 416)
	if response.Header.Get("Content-Range") != "bytes */10" {
		t.Fatalf("unexpected range response: %v", response.Header)
	}
	preview("notes.txt", "", 415)
}

func TestLocalFileTransfer(t *testing.T) {
	client := newTestClient(t)
	response, _ := client.request(t, "POST", "/api/auth/register", `{"username":"owner","password":"transfer","confirmPassword":"transfer"}`)
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode)
	}
	for _, name := range []string{"source/资料/空文件夹", "target", "archive"} {
		if err := os.MkdirAll(filepath.Join(client.filesDir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"source/资料/内容.txt", "source/笔记.txt", "archive/笔记.txt"} {
		if err := os.WriteFile(filepath.Join(client.filesDir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	apply := func(kind, source, destination string, want int, names ...string) {
		t.Helper()
		body, err := json.Marshal(files.Transfer{Kind: kind, Source: source, Names: names})
		if err != nil {
			t.Fatal(err)
		}
		query := url.Values{"path": {destination}}.Encode()
		resp, bodyText := client.request(t, "POST", "/api/files/transfer?"+query, string(body))
		if resp.StatusCode != want {
			t.Fatalf("%s to %s: got %d, want %d: %s", kind, destination, resp.StatusCode, want, bodyText)
		}
	}
	assertFile := func(name, want string) {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(client.filesDir, name))
		if err != nil || string(body) != want {
			t.Fatalf("%q = %q, %v", name, body, err)
		}
	}
	apply("move", "source", "archive", 409, "资料", "笔记.txt")
	assertFile("archive/笔记.txt", "archive/笔记.txt")
	assertFile("source/资料/内容.txt", "source/资料/内容.txt")
	apply("copy", "source", "archive", 409, "资料", "笔记.txt")
	if _, err := os.Stat(filepath.Join(client.filesDir, "archive/资料")); !os.IsNotExist(err) {
		t.Fatalf("a conflicting batch created a copy: %v", err)
	}
	apply("copy", "source", "target", 204, "资料", "笔记.txt")
	assertFile("target/资料/内容.txt", "source/资料/内容.txt")
	if info, err := os.Stat(filepath.Join(client.filesDir, "target/资料/空文件夹")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory was not copied: %v", err)
	}
	apply("move", ".", "source/资料", 400, "source")
	apply("copy", ".", "source/资料", 400, "source")
	apply("copy", "source", "source", 204, "笔记.txt")
	apply("copy", "source", "source", 204, "笔记.txt")
	assertFile("source/笔记 - 副本 2.txt", "source/笔记.txt")
	apply("move", "target", ".", 204, "资料", "笔记.txt")
	assertFile("资料/内容.txt", "source/资料/内容.txt")
	assertFile("笔记.txt", "source/笔记.txt")
	if items, err := os.ReadDir(filepath.Join(client.filesDir, "target")); err != nil || len(items) != 0 {
		t.Fatalf("move left entries in the source: %v, %v", items, err)
	}
}

func TestUndoLocalFileTransfer(t *testing.T) {
	client := newTestClient(t)
	request := func(method, route, input string, want int) *http.Response {
		t.Helper()
		resp, body := client.request(t, method, route, input)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, route, resp.StatusCode, want, body)
		}
		return resp
	}
	request("POST", "/api/auth/register", `{"username":"owner","password":"undo-test","confirmPassword":"undo-test"}`, 200)
	for _, name := range []string{"source/folder", "target"} {
		if err := os.MkdirAll(filepath.Join(client.filesDir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(client.filesDir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("source/folder/in.txt", "nested")
	write("source/out.txt", "original")
	apply := func(kind, target string) string {
		t.Helper()
		input := `{"kind":"` + kind + `","source":"source","names":["folder","out.txt"]}`
		resp := request("POST", "/api/files/transfer?path="+target, input, 204)
		id := resp.Header.Get("X-File-Undo")
		if id == "" {
			t.Fatal("missing transfer undo ID")
		}
		return id
	}
	undo := func(id string, want int) {
		t.Helper()
		request("POST", "/api/files/transfer/undo", `{"id":"`+id+`"}`, want)
	}

	id := apply("copy", "source")
	request("GET", "/api/files/download?path=source/out+-+%E5%89%AF%E6%9C%AC.txt", "", 200)
	undo(id, 204)
	undo(id, 410)
	request("GET", "/api/files/download?path=source/out+-+%E5%89%AF%E6%9C%AC.txt", "", 404)
	request("GET", "/api/files/download?path=source/out.txt", "", 200)

	id = apply("copy", "target")
	write("target/folder/in.txt", "edited after copying")
	undo(id, 409)
	request("GET", "/api/files/download?path=target/folder/in.txt", "", 200)
	request("GET", "/api/files/download?path=target/out.txt", "", 200)
	request("DELETE", "/api/files/selection?path=target", `{"names":["folder","out.txt"]}`, 204)

	id = apply("move", "target")
	write("source/out.txt", "new item at original path")
	undo(id, 409)
	request("GET", "/api/files?path=target/folder", "", 200)
	request("GET", "/api/files?path=source/folder", "", 404)
	request("DELETE", "/api/files?path=source/out.txt", "", 204)
	undo(id, 204)
	request("GET", "/api/files/download?path=source/folder/in.txt", "", 200)
	request("GET", "/api/files/download?path=source/out.txt", "", 200)
	request("GET", "/api/files/download?path=target/out.txt", "", 404)
}

func TestLocalFileBatchDownloadAndDelete(t *testing.T) {
	client := newTestClient(t)
	request := func(method, route, input string, want int) (*http.Response, string) {
		t.Helper()
		resp, body := client.request(t, method, route, input)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, route, resp.StatusCode, want, body)
		}
		return resp, body
	}
	request("POST", "/api/auth/register", `{"username":"owner","password":"batch-test","confirmPassword":"batch-test"}`, 200)
	if err := os.MkdirAll(filepath.Join(client.filesDir, "资料", "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"资料/nested.txt", "note #1.txt", "keep.txt"} {
		if err := os.WriteFile(filepath.Join(client.filesDir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	selection := `{"names":["资料","note #1.txt"]}`
	_, body := request("POST", "/api/files/downloads", selection, 200)
	var download struct{ URL string }
	if err := json.Unmarshal([]byte(body), &download); err != nil || download.URL == "" {
		t.Fatalf("invalid download link: %s", body)
	}
	response, body := request("GET", download.URL, "", 200)
	if response.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("unexpected archive content type: %s", response.Header.Get("Content-Type"))
	}
	archive, err := zip.NewReader(strings.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"资料/empty", "资料/nested.txt", "note #1.txt"} {
		file, err := archive.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		file.Close()
	}
	if file, err := archive.Open("keep.txt"); err == nil {
		file.Close()
		t.Fatal("archive contains a file outside the selection")
	}
	request("GET", download.URL, "", 410)
	request("DELETE", "/api/files/selection", `{"names":["资料","missing.txt"]}`, 404)
	request("GET", "/api/files/download?path=%E8%B5%84%E6%96%99/nested.txt", "", 200)
	request("DELETE", "/api/files/selection", selection, 204)
	_, body = request("GET", "/api/files", "", 200)
	var entries []files.Entry
	if err := json.Unmarshal([]byte(body), &entries); err != nil || len(entries) != 1 || entries[0].Name != "keep.txt" {
		t.Fatalf("unexpected listing after batch deletion: %s", body)
	}
}

func TestTextPreview(t *testing.T) {
	client := newTestClient(t)
	get := func(path string) (*http.Response, string) {
		t.Helper()
		return client.request(t, "GET", "/api/files/preview?format=text&path="+url.QueryEscape(path), "")
	}
	if resp, _ := get("doc.html"); resp.StatusCode != 401 {
		t.Fatal(resp.StatusCode)
	}
	client.request(t, "POST", "/api/auth/register", `{"username":"owner","password":"preview-test","confirmPassword":"preview-test"}`)
	const markup = "<b>文本</b>"
	prefix := strings.Repeat("a", (1<<20)-1)
	for name, data := range map[string]string{"doc.html": markup, "long.txt": prefix + "文字", "binary.txt": "a\x00b", ".indexer-upload-test": "pending"} {
		if err := os.WriteFile(filepath.Join(client.filesDir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	resp, body := get("doc.html")
	if resp.StatusCode != 200 || body != markup || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" || resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("X-Preview-Truncated") != "" {
		t.Fatalf("unexpected text response: %v %q", resp.Header, body)
	}
	resp, body = get("long.txt")
	if body != prefix || resp.Header.Get("X-Preview-Truncated") != "true" {
		t.Fatalf("bad truncation at %d", len(body))
	}
	for name, status := range map[string]int{"binary.txt": 415, ".": 415, "../doc.html": 400, ".indexer-upload-test": 400, "missing": 404} {
		if resp, _ := get(name); resp.StatusCode != status {
			t.Errorf("%s: got %d want %d", name, resp.StatusCode, status)
		}
	}
}

func TestGridThumbnail(t *testing.T) {
	client := newTestClient(t)
	const endpoint = "/api/files/thumbnail?path="
	if resp, _ := client.request(t, "GET", endpoint+"photo.PNG", ""); resp.StatusCode != 401 {
		t.Fatal(resp.StatusCode)
	}
	client.request(t, "POST", "/api/auth/register", `{"username":"owner","password":"thumbnail-test","confirmPassword":"thumbnail-test"}`)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 900, 450))); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"photo.PNG": picture.Bytes(), "broken.png": []byte("broken"), "doc.html": []byte("<b>" + strings.Repeat("a", 1020) + "测试"),
	} {
		if err := os.WriteFile(filepath.Join(client.filesDir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for url, width := range map[string]int{endpoint + "photo.PNG": 360, "/api/files/preview?path=photo.PNG": 900} {
		resp, data := client.request(t, "GET", url, "")
		cfg, err := png.DecodeConfig(strings.NewReader(data))
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || err != nil || cfg.Width != width || cfg.Height != width/2 {
			t.Errorf("%s: %d, %+v, %v", url, resp.StatusCode, cfg, err)
		}
	}
	resp, body := client.request(t, "GET", endpoint+"doc.html&format=text", "")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" || body != "<b>"+strings.Repeat("a", 1020) {
		t.Errorf("unexpected text snippet: %d, length %d", resp.StatusCode, len(body))
	}
	for name, status := range map[string]int{"doc.html": 415, "broken.png": 415, "../photo.PNG": 400, ".indexer-upload-test.png": 400, "missing.jpg": 404} {
		if resp, _ := client.request(t, "GET", endpoint+name, ""); resp.StatusCode != status {
			t.Errorf("%s: got %d want %d", name, resp.StatusCode, status)
		}
	}
}
