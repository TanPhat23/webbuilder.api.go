package httpx

import (
	"my-go-app/internal/authz"

	"github.com/gofiber/fiber/v3"
)

// ProjectAuthorizer builds Fiber middleware enforcing a project-scoped RBAC permission.
type ProjectAuthorizer interface {
	RequireProjectPermission(paramName string, perm authz.Permission) fiber.Handler
}

// Router wraps a single /api/v1 Fiber router (without global authentication middleware)
// and enforces authentication and project authorization per route.
type Router struct {
	api        fiber.Router
	auth       fiber.Handler
	authorizer ProjectAuthorizer
}

// NewRouter constructs a route-level Router over api (typically app.Group("/api/v1")).
func NewRouter(api fiber.Router, auth fiber.Handler, authorizer ProjectAuthorizer) *Router {
	return &Router{
		api:        api,
		auth:       auth,
		authorizer: authorizer,
	}
}

// Public mounts a route with no builder authentication middleware.
func (r *Router) Public(method, path string, handlers ...fiber.Handler) {
	r.register(method, path, handlers)
}

// Private mounts a route requiring builder authentication (Zitadel JWT or Agent Token).
func (r *Router) Private(method, path string, handlers ...fiber.Handler) {
	chain := make([]fiber.Handler, 0, 1+len(handlers))
	if r.auth != nil {
		chain = append(chain, r.auth)
	}
	chain = append(chain, handlers...)
	r.register(method, path, chain)
}

// Project mounts a route requiring builder authentication and a project RBAC permission on paramName.
func (r *Router) Project(method, path, paramName string, perm authz.Permission, handlers ...fiber.Handler) {
	permMW := fiber.Handler(func(c fiber.Ctx) error {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Authorizer is not configured"})
	})
	if r.authorizer != nil {
		permMW = r.authorizer.RequireProjectPermission(paramName, perm)
	}
	chain := make([]fiber.Handler, 0, 2+len(handlers))
	if r.auth != nil {
		chain = append(chain, r.auth)
	}
	chain = append(chain, permMW)
	chain = append(chain, handlers...)
	r.register(method, path, chain)
}

func (r *Router) register(method, path string, handlers []fiber.Handler) {
	if r.api == nil || len(handlers) == 0 {
		return
	}
	rest := make([]any, len(handlers)-1)
	for i := 1; i < len(handlers); i++ {
		rest[i-1] = handlers[i]
	}
	r.api.Add([]string{method}, path, handlers[0], rest...)
}

// PublicFiberRouter returns the bare /api/v1 Fiber router without auth middleware.
func (r *Router) PublicFiberRouter() fiber.Router {
	return r.api
}

// PrivateFiberRouter returns a fiber.Router adapter that prepends the builder auth middleware
// to every route registered on it, without adding group-level middleware to /api/v1.
func (r *Router) PrivateFiberRouter() fiber.Router {
	return &privateFiberRouter{api: r.api, auth: r.auth}
}

type privateFiberRouter struct {
	api  fiber.Router
	auth fiber.Handler
}

func (p *privateFiberRouter) prependAuth(handler any, handlers []any) (any, []any) {
	if p.auth == nil {
		return handler, handlers
	}
	rest := make([]any, 0, 1+len(handlers))
	rest = append(rest, handler)
	rest = append(rest, handlers...)
	return p.auth, rest
}

func (p *privateFiberRouter) Use(args ...any) fiber.Router {
	p.api.Use(args...)
	return p
}

func (p *privateFiberRouter) Get(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Get(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Head(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Head(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Post(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Post(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Put(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Put(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Delete(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Delete(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Connect(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Connect(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Options(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Options(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Trace(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Trace(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Patch(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Patch(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Add(methods []string, path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.Add(methods, path, first, rest...)
	return p
}

func (p *privateFiberRouter) All(path string, handler any, handlers ...any) fiber.Router {
	first, rest := p.prependAuth(handler, handlers)
	p.api.All(path, first, rest...)
	return p
}

func (p *privateFiberRouter) Group(prefix string, handlers ...any) fiber.Router {
	return &privateFiberRouter{
		api:  p.api.Group(prefix, handlers...),
		auth: p.auth,
	}
}

func (p *privateFiberRouter) RouteChain(path string) fiber.Register {
	return p.api.RouteChain(path)
}

func (p *privateFiberRouter) Route(prefix string, fn func(router fiber.Router), name ...string) fiber.Router {
	p.api.Route(prefix, func(sub fiber.Router) {
		if fn != nil {
			fn(&privateFiberRouter{api: sub, auth: p.auth})
		}
	}, name...)
	return p
}

func (p *privateFiberRouter) Name(name string) fiber.Router {
	p.api.Name(name)
	return p
}
