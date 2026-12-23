package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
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

	var entries []fileEntry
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
