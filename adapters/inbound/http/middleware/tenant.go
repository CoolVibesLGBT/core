package middleware

import (
	"core/adapters/inbound/http/views"
	domainuser "core/domain/user"

	"github.com/gofiber/fiber/v3"
)

type tenantKey struct{}

// Tenant resolves the tenant from the request host and selects its views.
// Hostname honors X-Forwarded-Host only from TRUSTED_PROXIES, so a client
// cannot pick another tenant with a header or query parameter.
func Tenant() fiber.Handler {
	return func(c fiber.Ctx) error {
		tenant := domainuser.TenantForHost(c.Hostname())
		c.Locals(tenantKey{}, tenant)
		if err := c.ViewBind(fiber.Map{views.TenantKey: tenant}); err != nil {
			return err
		}
		return c.Next()
	}
}

// CurrentTenant returns the tenant of the request, or the default tenant when
// the Tenant middleware did not run.
func CurrentTenant(c fiber.Ctx) domainuser.DomainKind {
	if tenant, ok := c.Locals(tenantKey{}).(domainuser.DomainKind); ok {
		return tenant
	}
	return domainuser.DefaultTenant
}
