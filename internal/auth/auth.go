// Package auth menyediakan middleware autentikasi API key berbasis Bearer token.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

type contextKey string

const identityContextKey contextKey = "auth_identity"

// Config menyimpan konfigurasi API key.
// Keys memetakan secret token ke identitas pemanggil (mis. "svc-payment").
type Config struct {
	Keys map[string]string
}

// ParseKeys mengurai string konfigurasi API keys.
// Format yang didukung:
//   - "token1=client1,token2=client2" (key dengan identitas)
//   - "token1,token2" (identitas default "client")
//   - Whitespace diabaikan.
func ParseKeys(raw string) *Config {
	cfg := &Config{Keys: make(map[string]string)}
	if strings.TrimSpace(raw) == "" {
		return cfg
	}

	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if idx := strings.IndexByte(entry, '='); idx != -1 {
			token := strings.TrimSpace(entry[:idx])
			ident := strings.TrimSpace(entry[idx+1:])
			if token != "" {
				if ident == "" {
					ident = "client"
				}
				cfg.Keys[token] = ident
			}
		} else {
			cfg.Keys[entry] = "client"
		}
	}
	return cfg
}

// Enabled mengembalikan true jika ada minimal satu key yang dikonfigurasi.
func (c *Config) Enabled() bool {
	return c != nil && len(c.Keys) > 0
}

// Validate memeriksa token menggunakan constant-time comparison atas
// hash SHA-256 kedua sisi, supaya waktu perbandingan tidak membocorkan
// panjang token yang valid.
func (c *Config) Validate(token string) (identity string, ok bool) {
	if !c.Enabled() {
		return "", false
	}
	candidate := sha256.Sum256([]byte(token))
	for validToken, ident := range c.Keys {
		want := sha256.Sum256([]byte(validToken))
		if subtle.ConstantTimeCompare(candidate[:], want[:]) == 1 {
			return ident, true
		}
	}
	return "", false
}

// Middleware membuat HTTP middleware untuk memvalidasi header Authorization: Bearer <token>.
// Jika auth tidak aktif (Keys kosong), request diteruskan langsung.
func Middleware(cfg *Config) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg == nil || !cfg.Enabled() {
				next.ServeHTTP(w, r)
				return
			}

			authHeader := r.Header.Get("Authorization")
			if authHeader == "" {
				writeUnauthorized(w, "header Authorization wajib diisi")
				return
			}

			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
				writeUnauthorized(w, "format Authorization harus 'Bearer <token>'")
				return
			}

			token := strings.TrimSpace(parts[1])
			identity, ok := cfg.Validate(token)
			if !ok {
				writeUnauthorized(w, "API key tidak valid")
				return
			}

			ctx := context.WithValue(r.Context(), identityContextKey, identity)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Identity mengambil identitas client dari request context.
func Identity(ctx context.Context) string {
	if v := ctx.Value(identityContextKey); v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func writeUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("WWW-Authenticate", `Bearer realm="jobqueue"`)
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"` + msg + `"}` + "\n"))
}
