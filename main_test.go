package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/crypto/bcrypt"
)

type testClient struct {
	app      *fiber.App
	cookie   *http.Cookie
	filesDir string
}

func newTestClient(t *testing.T) *testClient {
	t.Helper()
	dataDir := t.TempDir()
	db, err := openDatabase(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	filesDir := t.TempDir()
	filesRoot, err := os.OpenRoot(filesDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { filesRoot.Close() })
	app := (server{db: db, dataDir: dataDir, filesRoot: filesRoot, frontendDir: "frontend/dist"}).app()
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	return &testClient{app: app, filesDir: filesDir}
}

func (client *testClient) request(t *testing.T, method, path, body string) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "Indexer")
	if client.cookie != nil {
		req.AddCookie(client.cookie)
	}
	resp, err := client.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == sessionName && cookie.Value != "" {
			client.cookie = cookie
		}
	}
	return resp, string(data)
}

func TestSingleUserAuthAndSiteManagement(t *testing.T) {
	client := newTestClient(t)
	resp, body := client.request(t, "GET", "/api/auth/status", "")
	var status struct {
		Registered bool   `json:"registered"`
		Username   string `json:"username"`
	}
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &status) != nil || status.Registered {
		t.Fatalf("initial status %d %s", resp.StatusCode, body)
	}
	resp, _ = client.request(t, "POST", "/api/sites", `{"name":"Blocked","url":"https://example.com"}`)
	if resp.StatusCode != 401 {
		t.Fatalf("unauthenticated write returned %d", resp.StatusCode)
	}
	resp, _ = client.request(t, "POST", "/api/auth/register", `{"username":"owner","password":"correct-horse","confirmPassword":"correct-horse"}`)
	if resp.StatusCode != 200 || client.cookie == nil {
		t.Fatalf("register returned %d", resp.StatusCode)
	}
	resp, body = client.request(t, "GET", "/api/auth/status", "")
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &status) != nil || !status.Registered || status.Username != "owner" {
		t.Fatalf("registered status %d %s", resp.StatusCode, body)
	}
	resp, _ = client.request(t, "POST", "/api/auth/register", `{"username":"intruder","password":"other-pass1","confirmPassword":"other-pass1"}`)
	if resp.StatusCode != 409 {
		t.Fatalf("second registration returned %d", resp.StatusCode)
	}
	resp, body = client.request(t, "POST", "/api/sites", `{"name":"Example","url":"https://example.com","category":"Work","description":"Reference"}`)
	var item site
	if resp.StatusCode != 201 || json.Unmarshal([]byte(body), &item) != nil || item.ID == 0 || item.Name != "Example" {
		t.Fatalf("create returned %d %s", resp.StatusCode, body)
	}
	resp, _ = client.request(t, "PUT", "/api/sites/"+strconv.FormatInt(item.ID, 10), `{"name":"Updated","url":"https://example.org","category":"Notes","description":""}`)
	if resp.StatusCode != 204 {
		t.Fatalf("update returned %d", resp.StatusCode)
	}
	resp, body = client.request(t, "GET", "/api/sites", "")
	var items []site
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &items) != nil || len(items) != 1 || items[0].Name != "Updated" || items[0].Category != "Notes" {
		t.Fatalf("list returned %d %s", resp.StatusCode, body)
	}
	resp, _ = client.request(t, "DELETE", "/api/sites/"+strconv.FormatInt(item.ID, 10), "")
	if resp.StatusCode != 204 {
		t.Fatalf("delete returned %d", resp.StatusCode)
	}
	resp, _ = client.request(t, "POST", "/api/auth/logout", "{}")
	if resp.StatusCode != 204 {
		t.Fatalf("logout returned %d", resp.StatusCode)
	}
	resp, _ = client.request(t, "GET", "/api/sites", "")
	if resp.StatusCode != 401 {
		t.Fatalf("post-logout access returned %d", resp.StatusCode)
	}
}

func TestRegistrationRequiresSameOriginHeader(t *testing.T) {
	client := newTestClient(t)
	req := httptest.NewRequest("POST", "http://localhost/api/auth/register", strings.NewReader(`{"username":"owner","password":"correct-horse","confirmPassword":"correct-horse"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("request without origin header returned %d", resp.StatusCode)
	}
	resp, body := client.request(t, "GET", "/api/auth/status", "")
	var status struct {
		Registered bool `json:"registered"`
	}
	if json.Unmarshal([]byte(body), &status) != nil || status.Registered {
		t.Fatal("origin check created an account")
	}
}

func TestPasswordConfirmationAndLength(t *testing.T) {
	for name, password := range map[string]string{"one character": "字", "long unicode": strings.Repeat("很长🔑", 250)} {
		t.Run(name, func(t *testing.T) {
			client := newTestClient(t)
			in := credentials{Username: "owner", Password: password}
			check := func(path string, want int) {
				t.Helper()
				payload, err := json.Marshal(in)
				if err != nil {
					t.Fatal(err)
				}
				resp, _ := client.request(t, "POST", path, string(payload))
				if resp.StatusCode != want {
					t.Fatalf("%s: got %d, want %d", path, resp.StatusCode, want)
				}
			}
			check("/api/auth/register", 400)
			in.ConfirmPassword = password + " "
			check("/api/auth/register", 400)
			in.ConfirmPassword = password
			check("/api/auth/register", 200)
			client.cookie = nil
			in.ConfirmPassword = ""
			check("/api/auth/login", 200)
			in.Password += "x"
			check("/api/auth/login", 401)
		})
	}
}

func TestLegacyPasswordVerification(t *testing.T) {
	password := strings.Repeat("a", 72)
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if !passwordMatches(password, string(hash)) || passwordMatches(password+"x", string(hash)) {
		t.Fatal("legacy account must match its original password exactly")
	}
}
