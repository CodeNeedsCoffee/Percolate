package httpapi

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/CodeNeedsCoffee/Percolate/server/internal/plugin"
)

// The host's other programs, each an approved plugin of the service kind. One proves itself with a
// pass signed with the secret in its plugin.json: issuer its folder's name, audience "percolate",
// good for five minutes at most.

const longestPass = 5 * time.Minute

// service lets in a plugin that was approved with the scope.
func (a *api) service(scope string, h func(http.ResponseWriter, *http.Request, plugin.Plugin)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.services.worker == nil {
			unavailable(w)
			return
		}
		approved, err := a.services.worker.Approved(r.Context(), plugin.Service)
		if err != nil {
			writeError(w, err)
			return
		}
		pass := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		claims := &jwt.RegisteredClaims{}
		var from plugin.Plugin
		_, err = jwt.ParseWithClaims(pass, claims, func(*jwt.Token) (any, error) {
			for _, p := range approved {
				if p.Slug == claims.Issuer {
					from = p
					return []byte(p.Secret), nil
				}
			}
			return nil, errors.New("no such service")
		}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithAudience("percolate"), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
		if err != nil || claims.IssuedAt == nil || claims.ExpiresAt.Sub(claims.IssuedAt.Time) > longestPass {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "that pass isn't valid"})
			return
		}
		if !slices.Contains(from.Scopes, scope) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "this service wasn't given that"})
			return
		}
		h(w, r, from)
	}
}

func (a *api) openWishes(w http.ResponseWriter, r *http.Request, _ plugin.Plugin) {
	wishes, err := a.store.OpenWishes(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"wishes": wishes})
}
