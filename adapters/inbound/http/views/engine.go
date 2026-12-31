// Package views renders HTML templates per tenant.
//
// Every tenant sees the shared templates in the root directory, overlaid with
// its own files from tenants/<domain kind>. A tenant file replaces the shared
// file with the same relative path, whether it is a layout, page or partial.
package views

import (
	domainuser "core/domain/user"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"sync"

	"github.com/gofiber/fiber/v3"
	html "github.com/gofiber/template/html/v3"
)

const (
	// TenantKey is the view binding that selects the tenant. The tenant
	// middleware sets it, so handlers render without knowing the tenant.
	TenantKey = "Tenant"

	tenantsDirectory = "tenants"
)

var _ fiber.Views = (*Engine)(nil)

type Engine struct {
	root      fs.FS
	extension string

	mu      sync.RWMutex
	shared  fiber.Views
	tenants map[domainuser.DomainKind]fiber.Views
}

func New(root fs.FS, extension string) *Engine {
	return &Engine{root: root, extension: extension}
}

// Load discovers the tenant directories and parses all templates. A broken
// tenant is reported but does not take the other tenants down.
func (e *Engine) Load() error {
	shared := e.engine(sharedFS{e.root})
	failures := []error{shared.Load()}
	tenants := make(map[domainuser.DomainKind]fiber.Views)

	entries, err := fs.ReadDir(e.root, tenantsDirectory)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		failures = append(failures, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		kind := domainuser.DomainKind(entry.Name())
		if !domainuser.IsTenant(kind) {
			failures = append(failures, fmt.Errorf("views: %s/%s does not match a known tenant", tenantsDirectory, kind))
			continue
		}
		own, err := fs.Sub(e.root, tenantsDirectory+"/"+entry.Name())
		if err != nil {
			failures = append(failures, err)
			continue
		}
		engine := e.engine(overlayFS{own, sharedFS{e.root}})
		if err := engine.Load(); err != nil {
			failures = append(failures, fmt.Errorf("views: tenant %s: %w", kind, err))
		}
		// Kept even when broken: its renders must fail rather than fall back
		// to another brand's templates.
		tenants[kind] = engine
	}

	e.mu.Lock()
	e.shared, e.tenants = shared, tenants
	e.mu.Unlock()
	return errors.Join(failures...)
}

func (e *Engine) Render(out io.Writer, name string, binding any, layout ...string) error {
	e.mu.RLock()
	engine, tenants := e.shared, e.tenants
	e.mu.RUnlock()
	if engine == nil {
		return errors.New("views: templates are not loaded")
	}
	if values, ok := binding.(fiber.Map); ok {
		if kind, ok := values[TenantKey].(domainuser.DomainKind); ok && tenants[kind] != nil {
			engine = tenants[kind]
		}
	}
	return engine.Render(out, name, binding, layout...)
}

func (e *Engine) engine(files fs.FS) fiber.Views {
	return html.NewFileSystem(http.FS(files), e.extension)
}
