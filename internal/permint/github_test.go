package permint

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// mintKeyPEM generates an RSA key at runtime — never a committed PEM.
func mintKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

// mintItem is a bw item for the Mint tests: a runtime-generated private
// key in the notes, the fixture ids in the fields.
func mintItem(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf(`{"notes": %q, "fields": [{"name": "APP_ID", "value": "1234"}, {"name": "INSTALLATION_ID", "value": "5678"}]}`, mintKeyPEM(t))
}

// capturedRequest is one request the fake GitHub saw.
type capturedRequest struct {
	method, path, auth string
	body               []byte
}

// mintServer is an httptest GitHub standing in for api.github.com: it
// records every request and answers with status and body. The forge's
// baseURL is pointed at it for the test.
func mintServer(t *testing.T, status int, body string) (*httptest.Server, *[]capturedRequest) {
	t.Helper()
	var got []capturedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading request body: %v", err)
		}
		got = append(got, capturedRequest{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), body: b})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// forgeWith points a fresh forge at srv with a warm-Session bw item.
func forgeWith(t *testing.T, srv *httptest.Server) *githubForge {
	t.Helper()
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	return &githubForge{vault: &Vault{}, baseURL: srv.URL}
}

// decodeJWTPart decodes one base64url JWT part.
func decodeJWTPart(t *testing.T, part string) map[string]any {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Mint must POST to the installation-token endpoint with the RS256 App
// JWT as Bearer, the three permissions and the one Repo scope narrowed,
// no repository_ids.
func TestMintRequestShape(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated,
		`{"token":"lgh-token","expires_at":"2026-11-26T21:38:00Z"}`)
	forge := forgeWith(t, srv)
	token, expiry, err := forge.Mint(context.Background(), "github.com", "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if token != "lgh-token" {
		t.Errorf("token = %q, want lgh-token", token)
	}
	wantExpiry, _ := time.Parse(time.RFC3339, "2026-11-26T21:38:00Z")
	if !expiry.Equal(wantExpiry) {
		t.Errorf("expiry = %v, want %v", expiry, wantExpiry)
	}
	if len(*got) != 1 {
		t.Fatalf("requests = %d, want 1", len(*got))
	}
	req := (*got)[0]
	if req.method != http.MethodPost {
		t.Errorf("method = %s, want POST", req.method)
	}
	if want := "/app/installations/5678/access_tokens"; req.path != want {
		t.Errorf("path = %s, want %s", req.path, want)
	}
	if !strings.HasPrefix(req.auth, "Bearer ") {
		t.Fatalf("auth = %q, want a Bearer token", req.auth)
	}
	parts := strings.Split(strings.TrimPrefix(req.auth, "Bearer "), ".")
	if len(parts) != 3 {
		t.Fatalf("JWT = %d parts, want 3", len(parts))
	}
	header := decodeJWTPart(t, parts[0])
	if header["alg"] != "RS256" {
		t.Errorf("JWT alg = %v, want RS256", header["alg"])
	}
	claims := decodeJWTPart(t, parts[1])
	// iss is the App id from the bw item
	if claims["iss"] != "1234" {
		t.Errorf("JWT iss = %v, want 1234", claims["iss"])
	}
	var minted struct {
		Permissions   map[string]string `json:"permissions"`
		Repositories  []string          `json:"repositories"`
		RepositoryIDs []int64           `json:"repository_ids"`
	}
	if err := json.Unmarshal(req.body, &minted); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"contents": "write", "pull_requests": "write", "issues": "write"}
	if !reflect.DeepEqual(minted.Permissions, want) {
		t.Errorf("permissions = %v, want %v", minted.Permissions, want)
	}
	if !reflect.DeepEqual(minted.Repositories, []string{"r"}) {
		t.Errorf("repositories = %v, want [r] — the bare name, not the owner/name slug", minted.Repositories)
	}
	if len(minted.RepositoryIDs) != 0 || strings.Contains(string(req.body), "repository_ids") {
		t.Errorf("body = %s, want no repository_ids", req.body)
	}
}

// Revoke kills the Session token: DELETE on the installation-token
// endpoint with the SESSION token as Bearer.
func TestRevokeRequestShape(t *testing.T) {
	srv, got := mintServer(t, http.StatusNoContent, "")
	forge := &githubForge{baseURL: srv.URL} // the Vault is not needed: the token is the credential
	if err := forge.Revoke(context.Background(), "github.com", "lgh-token"); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 {
		t.Fatalf("requests = %d, want 1", len(*got))
	}
	req := (*got)[0]
	if req.method != http.MethodDelete {
		t.Errorf("method = %s, want DELETE", req.method)
	}
	if want := "/installation/token"; req.path != want {
		t.Errorf("path = %s, want %s", req.path, want)
	}
	if req.auth != "Bearer lgh-token" {
		t.Errorf("auth = %q, want the session token as Bearer", req.auth)
	}
}

// A corrupted or missing expiry from the API is a mint failure, not a
// panic — the decode or the nil check surfaces it.
func TestMintCorruptedExpiry(t *testing.T) {
	cases := []struct {
		name, response string
	}{
		{"garbage expiry", `{"token":"t","expires_at":"not-a-timestamp"}`},
		{"missing expiry", `{"token":"t"}`},
		{"no token", `{"expires_at":"2026-11-26T21:38:00Z"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := mintServer(t, http.StatusCreated, tc.response)
			forge := forgeWith(t, srv)
			token, expiry, err := forge.Mint(context.Background(), "github.com", "o/r")
			if err == nil {
				t.Fatalf("token %q expiry %v: want error", token, expiry)
			}
			if token != "" || !expiry.IsZero() {
				t.Errorf("token = %q expiry = %v, want empty on failure", token, expiry)
			}
		})
	}
}
