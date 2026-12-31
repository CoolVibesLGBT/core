package views

import (
	domainuser "core/domain/user"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gofiber/fiber/v3"
)

func file(content string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(content)} }

func sampleViews() fstest.MapFS {
	return fstest.MapFS{
		"layouts/main.html":                   file(`shared[{{embed}}]`),
		"pages/home.html":                     file(`home {{template "partials/nav" .}}`),
		"pages/about.html":                    file(`about`),
		"partials/nav.html":                   file(`shared-nav`),
		"tenants/kewlswap/layouts/main.html":  file(`kewl[{{embed}}]`),
		"tenants/kewlswap/partials/nav.html":  file(`kewl-nav`),
		"tenants/kewlswap/pages/swap.html":    file(`swap`),
		"tenants/coolvibes/pages/about.html":  file(`cool-about`),
		"tenants/coolvibes/pages/vibes.html":  file(`vibes`),
		"tenants/coolvibes/ignored/notes.txt": file(`{{broken`),
	}
}

func render(t *testing.T, engine *Engine, tenant domainuser.DomainKind, page string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := engine.Render(&out, page, fiber.Map{TenantKey: tenant}, "layouts/main")
	return out.String(), err
}

func TestTenantFilesOverrideSharedTemplates(t *testing.T) {
	engine := New(sampleViews(), ".html")
	if err := engine.Load(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tenant     domainuser.DomainKind
		page, want string
	}{
		{domainuser.KewlSwap, "pages/home", "kewl[home kewl-nav]"},
		{domainuser.KewlSwap, "pages/about", "kewl[about]"},
		{domainuser.KewlSwap, "pages/swap", "kewl[swap]"},
		{domainuser.CoolVibes, "pages/home", "shared[home shared-nav]"},
		{domainuser.CoolVibes, "pages/about", "shared[cool-about]"},
	} {
		if got, err := render(t, engine, tc.tenant, tc.page); err != nil || got != tc.want {
			t.Errorf("%s %s = %q, %v; want %q", tc.tenant, tc.page, got, err, tc.want)
		}
	}
	// One tenant's pages are not reachable from another, by either name.
	for _, page := range []string{"pages/swap", "tenants/kewlswap/pages/swap"} {
		if got, err := render(t, engine, domainuser.CoolVibes, page); err == nil {
			t.Errorf("coolvibes rendered %s: %q", page, got)
		}
	}
}

func TestLoadRejectsUnknownTenantDirectory(t *testing.T) {
	files := sampleViews()
	files["tenants/kewlswp/layouts/main.html"] = file(`typo`)
	if err := New(files, ".html").Load(); err == nil || !strings.Contains(err.Error(), "kewlswp") {
		t.Fatalf("Load() error = %v, want the unknown directory", err)
	}
}

func TestBrokenTenantFailsWithoutAffectingOthers(t *testing.T) {
	files := sampleViews()
	files["tenants/kewlswap/pages/home.html"] = file(`{{broken`)
	engine := New(files, ".html")
	if err := engine.Load(); err == nil || !strings.Contains(err.Error(), "kewlswap") {
		t.Fatalf("Load() error = %v, want the broken tenant", err)
	}
	if got, err := render(t, engine, domainuser.KewlSwap, "pages/home"); err == nil {
		t.Fatalf("broken tenant rendered %q", got)
	}
	if got, err := render(t, engine, domainuser.CoolVibes, "pages/home"); err != nil || got != "shared[home shared-nav]" {
		t.Fatalf("healthy tenant = %q, %v", got, err)
	}
}

func TestOverlayIsAValidFileSystem(t *testing.T) {
	files := sampleViews()
	own, err := fs.Sub(files, "tenants/kewlswap")
	if err != nil {
		t.Fatal(err)
	}
	if err := fstest.TestFS(overlayFS{own, sharedFS{files}}, "layouts/main.html", "pages/home.html", "pages/swap.html"); err != nil {
		t.Fatal(err)
	}
}

// Guards the real templates: a typo in a tenant directory or template fails CI.
func TestProjectViewsLoad(t *testing.T) {
	engine := New(os.DirFS("../../../../views"), ".html")
	if err := engine.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := render(t, engine, domainuser.DefaultTenant, "pages/home"); err != nil {
		t.Fatal(err)
	}
}
