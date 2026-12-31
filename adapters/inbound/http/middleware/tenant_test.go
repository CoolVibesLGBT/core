package middleware

import (
	"core/adapters/inbound/http/views"
	domainuser "core/domain/user"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/gofiber/fiber/v3"
)

func TestTenantLayoutFollowsRequestHost(t *testing.T) {
	files := fstest.MapFS{
		"layouts/main.html":                  {Data: []byte(`shared[{{embed}}]`)},
		"pages/home.html":                    {Data: []byte(`home`)},
		"tenants/kewlswap/layouts/main.html": {Data: []byte(`kewl[{{embed}}]`)},
	}
	for _, tc := range []struct {
		name, host, forwarded, query, want string
		trusted                            bool
	}{
		{name: "coolvibes", host: "coolvibes.gay", want: "shared[home]"},
		{name: "kewlswap", host: "kewlswap.com", want: "kewl[home]"},
		{name: "www, case and port", host: "WWW.KewlSwap.com:443", want: "kewl[home]"},
		{name: "api host", host: "api.kewlswap.io", want: "kewl[home]"},
		{name: "unknown host", host: "example.org", want: "shared[home]"},
		{name: "lookalike host", host: "kewlswap.com.example.org", want: "shared[home]"},
		{name: "query cannot switch", host: "coolvibes.gay", query: "?domain=kewlswap.com", want: "shared[home]"},
		{name: "untrusted forwarded host", host: "coolvibes.gay", forwarded: "kewlswap.com", want: "shared[home]"},
		{name: "trusted forwarded host", host: "10.0.0.1", forwarded: "kewlswap.com", trusted: true, want: "kewl[home]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := fiber.Config{Views: views.New(files, ".html"), TrustProxy: true}
			if tc.trusted {
				// app.Test connects from 0.0.0.0.
				config.TrustProxyConfig.Proxies = []string{"0.0.0.0"}
			}
			app := fiber.New(config)
			app.Use(Tenant())
			app.Get("/", func(c fiber.Ctx) error {
				return c.Render("pages/home", fiber.Map{"Title": "Home"}, "layouts/main")
			})
			request := httptest.NewRequest("GET", "/"+tc.query, nil)
			request.Host = tc.host
			if tc.forwarded != "" {
				request.Header.Set("X-Forwarded-Host", tc.forwarded)
			}
			response, err := app.Test(request)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = response.Body.Close() }()
			body, err := io.ReadAll(response.Body)
			if err != nil || string(body) != tc.want {
				t.Fatalf("body = %q, %v; want %q", body, err, tc.want)
			}
		})
	}
}

func TestTenantContentIsNotSharedAcrossTenants(t *testing.T) {
	var cache tenantContent
	load := func(tenant domainuser.DomainKind) func(webContent) webContent {
		return func(webContent) webContent {
			return webContent{categories: tenant, stars: tenant, preferences: tenant}
		}
	}
	var group sync.WaitGroup
	for range 50 {
		for _, tenant := range []domainuser.DomainKind{domainuser.CoolVibes, domainuser.KewlSwap} {
			group.Go(func() {
				if got := cache.get(tenant, load(tenant)); got.stars != tenant || got.categories != tenant {
					t.Errorf("%s received %v", tenant, got)
				}
			})
		}
	}
	group.Wait()

	cache.get(domainuser.KewlSwap, func(webContent) webContent {
		t.Error("complete content was loaded again")
		return webContent{}
	})
}
