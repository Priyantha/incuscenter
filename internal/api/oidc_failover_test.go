package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/ha"
)

func TestOIDCLeaderHandoff(t *testing.T) {
	ctx := context.Background()
	c := paritySetup(t, http.NotFound)
	a := ha.NewCoordinator(c.s.db, "a", "", "", "sqlite", time.Minute)
	b := ha.NewCoordinator(c.s.db, "b", "", "", "sqlite", time.Minute)
	take := func(node *ha.Coordinator) {
		t.Helper()
		if ok, e := node.TryAcquireOrRenew(ctx); !ok || e != nil {
			t.Fatal(e)
		}

	}
	take(a)
	c.s.SetHACoordinator(a)
	vault, err := crypto.NewVault(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	peer := NewServer(c.s.db, vault, auth.NewService(c.s.db, time.Hour, false), c.s.collector, c.s.alertEval, c.s.repl, c.s.sysBackup, "", nil)
	peer.SetHACoordinator(b)
	var drop atomic.Bool
	var challenge atomic.Value
	var exchanges atomic.Int32
	idp := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "https://" + r.Host
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			json.NewEncoder(w).Encode(map[string]string{"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "userinfo_endpoint": base + "/me"})
		case "/token":
			exchanges.Add(1)
			hash := sha256.Sum256([]byte(r.FormValue("code_verifier")))
			if r.FormValue("code") != "lab-code" || base64.RawURLEncoding.EncodeToString(hash[:]) != challenge.Load() {
				w.WriteHeader(400)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"access_token": "lab-token"})
		case "/me":
			if drop.Load() {
				if e := b.StepDown(ctx); e != nil {
					t.Error(e)
				}
			}
			if r.Header.Get("Authorization") != "Bearer lab-token" {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"sub": "lab-id", "preferred_username": "lab-user"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idp.Close()
	c.s.oidcTransport = idp.Client().Transport
	peer.oidcTransport = idp.Client().Transport
	_, err = c.s.db.Exec(`INSERT INTO oidc_config(id,enabled,issuer_url,client_id,redirect_url,auto_create_users) VALUES(1,1,?,'lab','https://control.example/api/v1/auth/oidc/callback',1)`, idp.URL)
	if err != nil {
		t.Fatal(err)
	}
	login := c.call(t, "GET", "auth/oidc/login", nil)
	if login.Code != 302 {
		t.Fatal(login.Body.String())
	}
	u, err := url.Parse(login.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	challenge.Store(u.Query().Get("code_challenge"))
	cookie := login.Result().Cookies()[0]
	handler := c.h
	callback := func(state string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/auth/oidc/callback?code=lab-code&state="+url.QueryEscape(state), nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	state := u.Query().Get("state")
	if err = a.StepDown(ctx); err != nil {
		t.Fatal(err)
	}
	if c.call(t, "GET", "auth/oidc/login", nil).Code != 503 || callback(state).Code != 503 {
		t.Fatal("standby handled OIDC")
	}
	take(b)
	handler = peer.Handler()
	if callback("invalid").Code != 400 || exchanges.Load() != 0 {
		t.Fatal("unexpected code exchange")
	}
	w := callback(state)
	if w.Code != 302 || exchanges.Load() != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	issued := false
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name != "incuscenter_oidc" && cookie.Value != "" {
			issued = true
		}
	}
	if !issued {
		t.Fatal("no session issued")
	}
	// Start another login and lose the term during userinfo.
	next := httptest.NewRecorder()
	handler.ServeHTTP(next, httptest.NewRequest("GET", "/api/v1/auth/oidc/login", nil))
	if next.Code != 302 {
		t.Fatal(next.Body.String())
	}
	u, err = url.Parse(next.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	challenge.Store(u.Query().Get("code_challenge"))
	cookie = next.Result().Cookies()[0]
	drop.Store(true)
	rejected := callback(u.Query().Get("state"))
	if rejected.Code != 503 {
		t.Fatalf("old leader returned %d", rejected.Code)
	}
	for _, v := range rejected.Result().Cookies() {
		if v.Value != "" {
			t.Fatal("old leader set session cookie")
		}
	}
}
