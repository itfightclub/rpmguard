package check

import (
	"context"
	"net/http"
	"net/url"

	"github.com/itfightclub/rpmguard/internal/repo"
)

// implement remote checks with an http.Client.
// Need net/http, net/url, and likely context.
// Inject the client so tests can use httptest and short timeouts.

type HTTPChecker struct {
	BaseURL *url.URL
	Client  *http.Client
}

func (c *HTTPChecker) Check(ctx context.Context, pkg repo.Package) Result {
	// Resolve the path against the BaseURL, issue HEAD, classify the response.
	return Result{Package: pkg}
}
