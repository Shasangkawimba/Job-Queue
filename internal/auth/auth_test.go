package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Shasangkawimba/Job-Queue/internal/auth"
)

func TestParseKeys(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		wantKeys   int
		wantValids map[string]string
	}{
		{
			name:     "empty",
			raw:      "",
			wantKeys: 0,
		},
		{
			name:     "single key without name",
			raw:      "secret123",
			wantKeys: 1,
			wantValids: map[string]string{
				"secret123": "client",
			},
		},
		{
			name:     "multiple keys with identity",
			raw:      "key1=producer, key2=consumer , key3 ",
			wantKeys: 3,
			wantValids: map[string]string{
				"key1": "producer",
				"key2": "consumer",
				"key3": "client",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := auth.ParseKeys(tt.raw)
			if len(cfg.Keys) != tt.wantKeys {
				t.Fatalf("len(Keys) = %d, want %d", len(cfg.Keys), tt.wantKeys)
			}
			for k, wantIdent := range tt.wantValids {
				ident, ok := cfg.Validate(k)
				if !ok {
					t.Fatalf("expected key %q to be valid", k)
				}
				if ident != wantIdent {
					t.Fatalf("for key %q got ident %q, want %q", k, ident, wantIdent)
				}
			}
		})
	}
}

func TestMiddleware(t *testing.T) {
	cfg := auth.ParseKeys("secret123=test-worker")

	handler := auth.Middleware(cfg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ident := auth.Identity(r.Context())
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok: " + ident))
	}))

	t.Run("missing authorization header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/jobs", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
		}
	})

	t.Run("invalid scheme", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/jobs", nil)
		req.Header.Set("Authorization", "Basic secret123")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
		}
	})

	t.Run("invalid token", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/jobs", nil)
		req.Header.Set("Authorization", "Bearer wrongtoken")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
		}
	})

	t.Run("valid token injects identity", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/jobs", nil)
		req.Header.Set("Authorization", "Bearer secret123")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if got := rec.Body.String(); got != "ok: test-worker" {
			t.Fatalf("body = %q, want %q", got, "ok: test-worker")
		}
	})

	t.Run("disabled auth allows all requests", func(t *testing.T) {
		disabledHandler := auth.Middleware(auth.ParseKeys(""))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/v1/jobs", nil)
		rec := httptest.NewRecorder()

		disabledHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})
}
