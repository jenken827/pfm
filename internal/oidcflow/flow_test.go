package oidcflow

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

type fakeOIDC struct {
	t      *testing.T
	server *httptest.Server
	issuer string
	key    *rsa.PrivateKey
	nonce  string
}

func newFakeOIDC(t *testing.T) *fakeOIDC {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeOIDC{t: t, key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		base := f.issuer
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                base,
			"authorization_endpoint":                base + "/authorize",
			"token_endpoint":                        base + "/token",
			"jwks_uri":                              base + "/jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		pub := &f.key.PublicKey
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA", "kid": "test", "use": "sig", "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "test-code" {
			http.Error(w, "bad code", http.StatusBadRequest)
			return
		}
		claims := jwt.MapClaims{
			"iss": f.issuer, "sub": "subject-1", "aud": "client-id",
			"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(),
			"nonce": f.nonce, "preferred_username": "alice", "name": "Alice",
			"email": "alice@example.com", "groups": []string{"homekeeper-users"},
		}
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "test"
		idToken, err := token.SignedString(f.key)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access", "token_type": "Bearer", "id_token": idToken,
		})
	})
	f.server = httptest.NewServer(mux)
	f.issuer = f.server.URL
	t.Cleanup(f.server.Close)
	return f
}

func TestAuthorizationCodePKCEFlowAndPoll(t *testing.T) {
	fake := newFakeOIDC(t)
	flow := New(Config{
		Issuer: fake.issuer, ClientID: "client-id", ClientSecret: "client-secret",
		RedirectURL: "http://app.example/auth/oidc/callback",
	})
	loginID, authURL, err := flow.Start(context.Background(), "/web/")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("auth url missing state/nonce/pkce: %s", authURL)
	}
	if q.Get("redirect_uri") != "http://app.example/auth/oidc/callback" || q.Get("client_id") != "client-id" {
		t.Fatalf("auth url missing client/redirect: %s", authURL)
	}
	fake.nonce = q.Get("nonce")
	if got := flow.Poll(loginID); got.Status != StatusPending {
		t.Fatalf("before callback status = %q, want pending", got.Status)
	}
	claims, callbackLoginID, next, err := flow.Callback(context.Background(), "test-code", q.Get("state"))
	if err != nil {
		t.Fatalf("Callback: %v", err)
	}
	if callbackLoginID != loginID || next != "/web/" {
		t.Fatalf("callback ids = %q/%q, want %q//web/", callbackLoginID, next, loginID)
	}
	if claims.Subject != "subject-1" || claims.Username != "alice" || len(claims.Groups) != 1 {
		t.Fatalf("claims = %+v", claims)
	}
	flow.Complete(loginID, "local-jwt", time.Now().Add(time.Hour).Unix(), "42", "alice")
	res := flow.Poll(loginID)
	if res.Status != StatusOK || res.Token != "local-jwt" || res.UserID != "42" {
		t.Fatalf("poll result = %+v", res)
	}
	if res2 := flow.Poll(loginID); res2.Status != StatusNotFound {
		t.Fatalf("result should be one-shot, got %+v", res2)
	}
}

func TestCallbackRejectsWrongNonce(t *testing.T) {
	fake := newFakeOIDC(t)
	flow := New(Config{
		Issuer: fake.issuer, ClientID: "client-id", ClientSecret: "client-secret",
		RedirectURL: "http://app.example/auth/oidc/callback",
	})
	_, authURL, err := flow.Start(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	q, _ := url.ParseQuery(strings.SplitN(authURL, "?", 2)[1])
	fake.nonce = "wrong-nonce"
	if _, _, _, err := flow.Callback(context.Background(), "test-code", q.Get("state")); err == nil {
		t.Fatal("callback with wrong nonce should fail")
	}
}
