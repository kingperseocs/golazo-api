package handler

import (
	"crypto/subtle"
	"log/slog"
	"net/http"
)

// RequireAdminKey deja pasar solo las peticiones que traen la clave de administrador correcta en el header X-Admin-Key
func RequireAdminKey(adminKey string, logger *slog.Logger) func(http.Handler) http.Handler {
	expected := []byte(adminKey)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got := []byte(r.Header.Get("X-Admin-Key"))

			// ConstTimeCompare tarda lo mismo acierte o no en qué carácter falla: así nadie puede adivinar la clave midiendo tiempos.
			if len(got) == 0 || subtle.ConstantTimeCompare(got, expected) != 1 {
				logger.Warn("intento de acceso de administrador rechazado", "path", r.URL.Path)
				writeError(w, logger, http.StatusUnauthorized, "unauthorized", "clave de administrador inválida")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
