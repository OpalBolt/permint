package permint

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v88/github"
)

// Forge is the seam the Session lifecycle hangs on: Mint at launch,
// Revoke at stop. GitHub is the only Forge in v1.
type Forge interface {
	Mint(ctx context.Context, host, slug string) (token string, expiry time.Time, err error)
	Revoke(ctx context.Context, host, token string) error
}

// githubForge is the Forge for github.com: it loads the Host's Minting
// secret from the Vault and exchanges it for a short-lived installation
// token. baseURL is empty in production — api.github.com; tests point it
// at an httptest server.
type githubForge struct {
	vault   *Vault
	baseURL string
}

// mintedPermissions is the promise README's setup section makes: these
// three and nothing else. The mint call is where the promise becomes
// true.
var mintedPermissions = &github.InstallationPermissions{
	Contents:     github.Ptr("write"),
	PullRequests: github.Ptr("write"),
	Issues:       github.Ptr("write"),
}

// Mint exchanges the Host's Minting secret for a fresh Session token:
// an RS256 App JWT (ghinstallation) signs the POST to the
// installation-token endpoint with the three permissions and the one
// Repo scope narrowed; GitHub 422s a repo the installation does not
// cover, so the mint itself fails closed. Never `gh token generate`.
func (f *githubForge) Mint(ctx context.Context, host, slug string) (string, time.Time, error) {
	secret, err := f.vault.LoadSecret(host)
	if err != nil {
		return "", time.Time{}, err
	}
	appID, err := strconv.ParseInt(secret.AppID, 10, 64)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("APP_ID for %s is not an integer", host)
	}
	installationID, err := strconv.ParseInt(secret.InstallationID, 10, 64)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("INSTALLATION_ID for %s is not an integer", host)
	}
	// NewAppsTransport signs every request with the RS256 App JWT —
	// exactly the auth the mint endpoint wants; the PEM is parsed here.
	at, err := ghinstallation.NewAppsTransport(http.DefaultTransport, appID, []byte(secret.PrivateKeyPEM))
	if err != nil {
		return "", time.Time{}, err
	}
	client, err := f.client(at)
	if err != nil {
		return "", time.Time{}, err
	}
	tok, _, err := client.Apps.CreateInstallationToken(ctx, installationID,
		&github.InstallationTokenOptions{
			Permissions: mintedPermissions,
			// GitHub resolves repositories as bare names within the
			// installation's account — an owner/name slug 422s as a
			// repo that does not exist
			Repositories: []string{slug[strings.LastIndexByte(slug, '/')+1:]},
		})
	if err != nil {
		return "", time.Time{}, err
	}
	if tok.GetToken() == "" {
		return "", time.Time{}, errors.New("mint response has no token")
	}
	// a non-integer or missing expires_at failed the decode above or
	// lands here — a mint failure either way, never a panic
	if tok.ExpiresAt == nil {
		return "", time.Time{}, errors.New("mint response has no expiry")
	}
	return tok.GetToken(), tok.ExpiresAt.Time, nil
}

// Revoke kills a Session token: DELETE on the installation-token
// endpoint with the SESSION token itself as the credential.
func (f *githubForge) Revoke(ctx context.Context, host, token string) error {
	client, err := f.client(bearerTransport{token: token})
	if err != nil {
		return err
	}
	if _, err := client.Apps.RevokeInstallationToken(ctx); err != nil {
		return fmt.Errorf("revoke failed: %w", err)
	}
	return nil
}

// client is a go-github client riding on rt; an empty baseURL keeps
// api.github.com.
func (f *githubForge) client(rt http.RoundTripper) (*github.Client, error) {
	opts := []github.ClientOptionsFunc{
		github.WithHTTPClient(&http.Client{Transport: rt}),
	}
	if f.baseURL != "" {
		base := f.baseURL
		opts = append(opts, github.WithURLs(&base, nil)) // WithURLs adds the trailing slash
	}
	c, err := github.NewClient(opts...)
	if err != nil {
		return nil, fmt.Errorf("bad forge base url: %w", err)
	}
	return c, nil
}

// bearerTransport adds one static Bearer token to every request — the
// Session token riding to the revoke endpoint.
type bearerTransport struct {
	token string
}

func (t bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(r)
}
