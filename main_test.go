package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"

	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"shipipa/internal/asc"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLocalPageBoundary(t *testing.T) {
	s := service{host: "127.0.0.1:48727", secret: "test-session"}
	h := s.handler()
	for _, tt := range []struct {
		name, method, path, host, origin, token string
		code                                    int
	}{
		{"ok", "POST", "/api/status", s.host, "http://" + s.host, s.secret, 200},
		{"missing session", "POST", "/api/status", s.host, "http://" + s.host, "", 403},
		{"cross origin", "POST", "/api/status", s.host, "https://unrelated.invalid", s.secret, 403},
		{"rebinding", "POST", "/api/status", "unrelated.invalid", "http://" + s.host, s.secret, 403},
		{"read api", "GET", "/api/status", s.host, "http://" + s.host, s.secret, 403},
		{"preflight", "OPTIONS", "/api/status", s.host, "http://" + s.host, s.secret, 403},
		{"hidden", "GET", "/main.go", s.host, "", "", 404},
		{"page", "GET", "/", s.host, "", "", 200},
		{"assets", "GET", "/app.js", s.host, "", "", 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, "http://"+tt.host+tt.path, strings.NewReader("{}"))
			r.Header.Set("Origin", tt.origin)
			r.Header.Set("X-Session", tt.token)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tt.code || w.Header().Get("Access-Control-Allow-Origin") != "" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
				t.Errorf("status %d / headers %+v", w.Code, w.Header())
			}
			if tt.path == "/app.js" && !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
				t.Error("js mime")
			}
			if strings.Contains(w.Body.String(), s.secret) {
				t.Error("session leaked")
			}
		})
	}
}
func TestLocalConfig(t *testing.T) {
	dir := t.TempDir()
	s := service{storage: filepath.Join(dir, "receipts")}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kd, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	c := asc.Config{KeyID: "TEST012345", Individual: true, KeyPath: filepath.Join(dir, "测试.p8")}
	priv := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd})
	if e := os.WriteFile(c.KeyPath, priv, 0600); e != nil {
		t.Fatal(e)
	}
	if err := s.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	if err := s.saveConfig(c); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("credentials or metadata written to disk")
	}
	if v, ok := s.readConfig(); !ok || v != c {
		t.Error("wrong config restored")
	}
	ctx := context.Background()
	if _, e := s.action(ctx, "forget", input{}); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.readConfig(); ok {
		t.Error("config persists")
	}
	if p, e := os.ReadFile(c.KeyPath); e != nil || !bytes.Equal(priv, p) {
		t.Fatal("key was modified")
	}
	if validPath(`\\server\share\a.p8`, ".p8") || validPath("//server/share/test.ipa", ".ipa") || validPath("relative.p8", ".p8") {
		t.Error("remote or relative path accepted")
	}
}
func TestUploadPreconditions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "test.ipa")
	previewArchive(t, p)
	s := service{}
	if e := s.start(input{Path: p, Bundle: "different", Intent: "start", Job: strings.Repeat("1", 32)}); e == nil || !strings.Contains(e.Error(), "变化") {
		t.Fatalf("missing metadata guard %v", e)
	}
	if s.data().Active {
		t.Error("unexpected task")
	}
}
func TestSelectionAfterCompletion(t *testing.T) {
	p := filepath.Join(t.TempDir(), "another.ipa")
	previewArchive(t, p)
	s := service{current: task{Event: asc.Event{Phase: "done"}, IPA: "old.ipa"}}
	ctx := context.Background()
	if _, err := s.action(ctx, "select", input{Path: p}); err != nil {
		t.Fatal(err)
	}
	init, err := s.action(ctx, "init", input{})
	if err != nil {
		t.Fatal(err)
	}
	if init.(obj)["path"] != p || s.data().Phase != "" {
		t.Error("stale result restored after a new selection")
	}
}

func waitIdle(t *testing.T, s *service) task {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if v := s.data(); !v.Active {
			return v
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("local job did not settle")
	return task{}
}
func TestSimultaneousClickAndRestore(t *testing.T) {
	dir := t.TempDir()
	path, cfg := makeFixture(t, dir)
	sim := &previewTransport{delay: time.Millisecond}
	offline(t, sim)
	s := &service{storage: filepath.Join(dir, "receipts")}
	in := input{Path: path, Config: cfg, Job: strings.Repeat("a", 32), Intent: "start", Bundle: "org.example.orbit", Build: "42", Version: "1.2.3"}
	ctx := t.Context()
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = s.action(ctx, "start", in)
		}()
	}
	wg.Wait()
	v := waitIdle(t, s)
	if v.Phase != "done" || v.Confirmed != v.Total || v.Next != "other" {
		t.Fatal(v)
	}
	before := sim.trace()
	for _, action := range []string{"POST api.appstoreconnect.apple.com/v1/buildUploads", "POST api.appstoreconnect.apple.com/v1/buildUploadFiles", "PUT storage.invalid/qa0", "PUT storage.invalid/qa1", "PATCH "} {
		if strings.Count(before, action) != 1 {
			t.Fatal("unexpected write count", action, before)
		}
	}
	if err := s.start(in); err != nil {
		t.Fatal(err)
	}
	if waitIdle(t, s).Job != v.Job || sim.trace() != before {
		t.Fatal("replayed request")
	}
	// A new process has no credentials in memory. Re-selecting an identical
	// archive must confirm the old job with read-only requests.
	again := &service{storage: s.storage}
	in.Job = strings.Repeat("b", 32)
	if e := again.start(in); e != nil {
		t.Fatal(e)
	}
	finished := waitIdle(t, again)
	if finished.Phase != "done" || !strings.Contains(finished.Message, "本次没有发送文件") {
		t.Fatal(finished)
	}
	for _, r := range strings.Split(strings.TrimSpace(strings.TrimPrefix(sim.trace(), before)), "\n") {
		if !strings.HasPrefix(r, "GET ") {
			t.Fatal("new write on restart")
		}
	}
	if _, saved := again.readConfig(); saved {
		t.Fatal("persisted configuration")
	}
}
func TestStartExitAndStaleCancel(t *testing.T) {
	s := &service{starting: true, exit: make(chan struct{}, 1)}
	if _, e := s.action(t.Context(), "exit", input{}); e == nil {
		t.Fatal("exit allowed during preflight")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.starting = false
	s.current = task{Active: true, Job: "current"}
	s.cancel = cancel
	if _, e := s.action(t.Context(), "cancel", input{Job: "old"}); e == nil || ctx.Err() != nil {
		t.Fatal("stale cancel accepted")
	}
	if _, e := s.action(t.Context(), "cancel", input{Job: "current"}); e != nil || ctx.Err() == nil {
		t.Fatal("valid cancellation lost")
	}
	s.current = task{}
	if _, e := s.action(t.Context(), "exit", input{}); e != nil {
		t.Fatal(e)
	}
	if e := s.start(input{Job: strings.Repeat("a", 32), Intent: "start"}); e == nil {
		t.Fatal("start after exit")
	}
}
func TestRefuseLegacyCredentialPersistence(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "settings.json")
	if e := os.WriteFile(old, []byte(`{"keyId":"OLD0000000","keyPath":"legacy-marker.p8"}`), 0600); e != nil {
		t.Fatal(e)
	}
	s := service{storage: filepath.Join(dir, "receipts-v1")}
	out, e := s.action(t.Context(), "init", input{})
	if e != nil || out.(obj)["saved"].(bool) || out.(obj)["config"].(asc.Config).KeyPath != "" {
		t.Fatal("legacy config reused")
	}
	if _, e := s.action(t.Context(), "forget", input{}); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(old); e != nil {
		t.Fatal("old file removed")
	}
}
