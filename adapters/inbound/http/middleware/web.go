package middleware

import (
	"core/application/types"
	usecases "core/application/usecases"
	domainuser "core/domain/user"
	"sync"

	"github.com/gofiber/fiber/v3"
)

type webContent struct {
	categories, stars, preferences any
}

func (w webContent) complete() bool {
	return w.categories != nil && w.stars != nil && w.preferences != nil
}

// tenantContent caches the shared page content separately for every tenant.
type tenantContent struct {
	mu       sync.RWMutex
	byTenant map[domainuser.DomainKind]webContent
}

// get returns the cached content, loading it until every part is available.
// The lock is not held while loading, so a slow load blocks no other tenant.
func (t *tenantContent) get(tenant domainuser.DomainKind, load func(webContent) webContent) webContent {
	t.mu.RLock()
	content := t.byTenant[tenant]
	t.mu.RUnlock()
	if content.complete() {
		return content
	}
	content = load(content)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byTenant == nil {
		t.byTenant = make(map[domainuser.DomainKind]webContent)
	}
	t.byTenant[tenant] = content
	return content
}

// WebMiddleware must run after Tenant.
func WebMiddleware(s *usecases.PostService) fiber.Handler {
	var cache tenantContent

	return func(c fiber.Ctx) error {
		tenant := CurrentTenant(c)
		content := cache.get(tenant, func(content webContent) webContent {
			domain := string(tenant)
			if categories, err := s.GetPillarsWithClusters(types.Filter{
				Context: c.Context(),
				Domain:  &domain,
			}); err == nil {
				content.categories = categories
			}
			if stars, _, err := s.FetchNearbyUsers(types.Filter{
				Context: c.Context(),
				Domain:  &domain,
				Limit:   20,
			}); err == nil {
				content.stars = stars
			}
			if preferences, err := s.GetPreferences(); err == nil {
				content.preferences = preferences
			}
			return content
		})

		c.Locals("Categories", content.categories)
		c.Locals("Stars", content.stars)
		c.Locals("Preferences", content.preferences)
		return c.Next()
	}
}
