package asc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// All requests are intercepted by mockTransport. The virtual clock lets us
// exercise real timeout and cancellation paths without waiting on wall time.
const sampleLink = "https://storage.invalid/qa?Signature=PRIVATE_SENTINEL"

func TestTransportReadRetry(t *testing.T) {
	for _, tc := range []struct {
		status, wantCalls int
		header            string
		delay             time.Duration
	}{
		{408, 3, "", 3 * time.Second},
		{429, 3, "4", 8 * time.Second},
		{503, 3, "date", 14 * time.Second},
		{503, 3, "bad", 3 * time.Second},
		{503, 1, "31", 0},
		{429, 1, "18446744073709551616", 0},
		{401, 1, "", 0}, {403, 1, "", 0}, {409, 1, "", 0}, {422, 1, "", 0},
	} {
		t.Run(fmt.Sprintf("%d-%s", tc.status, tc.header), func(t *testing.T) {
			c, _ := fixture(t, false)
			c.backoff = time.Second
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				attempts := 0
				c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
					attempts++
					header := tc.header
					if header == "date" {
						header = time.Now().UTC().Add(7 * time.Second).Format(http.TimeFormat)
					}
					res := fakeResponse(r, tc.status, `{"errors":[{"code":"BAD_BUILD","detail":"`+sampleLink+`"}]}`)
					res.Header.Set("Retry-After", header)
					return res, nil
				})
				_, err := c.Lookup(t.Context(), bundle)
				if err == nil || ambiguous(err) || !strings.Contains(err.Error(), "BAD_BUILD") || strings.Contains(err.Error(), "PRIVATE_SENTINEL") {
					t.Fatal("unsafe error or retry classification")
				}
				if attempts != tc.wantCalls || time.Since(start) != tc.delay {
					t.Fatalf("got %d attempts after %v", attempts, time.Since(start))
				}
			})
		})
	}
}

func TestTransportWriteOutcomes(t *testing.T) {
	for _, method := range []string{"POST", "PATCH"} {
		ok := 201
		path := "buildUploads"
		if method == "PATCH" {
			ok = 200
			path = "buildUploadFiles/file-2"
		}
		for _, tc := range []struct {
			status  int
			body    string
			unknown bool
		}{
			{0, "", true}, {401, "", false}, {403, "", false}, {408, "", true},
			{409, "", false}, {422, "", false}, {429, "", false}, {503, "", true},
			{ok, "{", true}, {ok, `{"data":null}`, true}, {ok, `{"data":{"id":"../x"}}`, true},
			{202, `{"data":{"id":"ok"}}`, true},
			{ok, `{"data":{"id":"file-2","type":"apps"}}`, true},
		} {
			t.Run(fmt.Sprintf("%s-%d", method, tc.status), func(t *testing.T) {
				c, _ := fixture(t, false)
				n := 0
				c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
					n++
					defer r.Body.Close()
					if r.GetBody != nil {
						t.Fatal("write body can be automatically replayed")
					}
					if tc.status == 0 {
						return nil, fmt.Errorf("%s %s", sampleLink, r.Header.Get("Authorization"))
					}
					return fakeResponse(r, tc.status, tc.body), nil
				})
				err := c.api(t.Context(), method, path, obj{}, &obj{})
				if err == nil || ambiguous(fmt.Errorf("wrapped: %w", err)) != tc.unknown || n != 1 {
					t.Fatal("incorrect classification or replayed write")
				}
				for e := err; e != nil; e = errors.Unwrap(e) {
					if strings.Contains(e.Error(), "Bearer ") || strings.Contains(e.Error(), "PRIVATE_SENTINEL") {
						t.Fatal("sensitive transport error")
					}
				}
			})
		}
	}
}

func TestTransportClocks(t *testing.T) {
	c, f := fixture(t, false)
	synctest.Test(t, func(t *testing.T) {
		c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
			if r.Body != nil {
				defer r.Body.Close()
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		start := time.Now()
		err := c.api(t.Context(), "POST", "buildUploads", obj{}, &obj{})
		if !ambiguous(err) || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != apiDeadline {
			t.Fatalf("request deadline %v", err)
		}
		part := operation{Method: "PUT", URL: sampleLink, Length: 4}
		start = time.Now()
		again, err := c.put(t.Context(), f, part, func(int64) {})
		if !again || err == nil || time.Since(start) != partIdle {
			t.Fatalf("idle guard %v", err)
		}

		for _, method := range []string{"GET", "PUT"} {
			ctx, cancel := context.WithCancel(t.Context())
			c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
				if r.Body != nil {
					defer r.Body.Close()
				}
				res := fakeResponse(r, 429, sampleLink)
				res.Header.Set("Retry-After", "30")
				return res, nil
			})
			start = time.Now()
			time.AfterFunc(time.Second, cancel)
			if method == "GET" {
				_, err = c.Lookup(ctx, bundle)
			} else {
				again, err = c.put(ctx, f, part, func(int64) {})
				if again {
					t.Fatal("cancelled PUT replayable")
				}
			}
			cancel()
			if !errors.Is(err, context.Canceled) || time.Since(start) != time.Second {
				t.Fatalf("delay cancellation failed for %s", method)
			}
		}
	})
}

func TestTransportStorage(t *testing.T) {
	c, f := fixture(t, false)
	part := operation{Method: "PUT", URL: sampleLink, Length: 4}
	for _, tc := range []struct {
		name   string
		status int
		header string
		again  bool
		delay  time.Duration
	}{
		{"throttle", 429, "5", true, 5 * time.Second},
		{"busy", 503, "60", false, 0},
		{"expired", 403, "", false, 0},
		{"redirect", 302, "", false, 0},
		{"early success", 200, "", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				var old io.ReadCloser
				c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					old = r.Body
					res := fakeResponse(r, tc.status, sampleLink)
					res.Header.Set("Retry-After", tc.header)
					res.Header.Set("Location", "https://redirect.invalid/")
					return res, nil
				})
				start := time.Now()
				again, err := c.put(t.Context(), f, part, func(int64) { t.Fatal("late progress notification") })
				if calls != 1 || err == nil || strings.Contains(err.Error(), "PRIVATE_SENTINEL") || again != tc.again || time.Since(start) != tc.delay {
					t.Fatal("unexpected storage outcome")
				}
				if _, err := old.Read(make([]byte, 1)); !errors.Is(err, io.ErrClosedPipe) {
					t.Fatal("attempt still publishing progress")
				}
			})
		})
	}
}

func TestTransportOperationBoundary(t *testing.T) {
	base := operation{Method: "PUT", URL: sampleLink, Length: 4}
	for _, host := range []string{"127.0.0.1", "[::1]", "localhost", "storage.local", "node.localhost", "test.lan", "a.internal", "host.home.arpa", "storage.invalid:80", "a..invalid", "u@storage.invalid", "foo.invalid#x"} {
		op := base
		op.URL = "https://" + host + "/?sig=PRIVATE_SENTINEL"
		if err := checkOperation(op); err == nil || strings.Contains(err.Error(), "PRIVATE_SENTINEL") {
			t.Errorf("accepted or echoed forbidden target %s", host)
		}
	}
	for _, name := range []string{"Authorization", "aUThorization", "Cookie", "Connection", "Proxy-Authorization", "Transfer-Encoding", "X-Forwarded-Host", "X-Header\r\nX", "Host", "Content-Length", "Trailer", "Origin", "Referer"} {
		op := base
		op.RequestHeaders = []struct{ Name, Value string }{{name, "PRIVATE_SENTINEL"}}
		if err := checkOperation(op); err == nil || strings.Contains(err.Error(), "PRIVATE_SENTINEL") {
			t.Errorf("accepted unsafe %s", name)
		}
	}
	op := base
	op.RequestHeaders = []struct{ Name, Value string }{{"X-Part", "1\r\nX-Part:2"}}
	if checkOperation(op) == nil {
		t.Fatal("accepted control bytes")
	}
	op.RequestHeaders = []struct{ Name, Value string }{{"Host", "storage.invalid"}, {"host", "storage.invalid"}}
	if checkOperation(op) == nil {
		t.Fatal("accepted duplicate host")
	}
	for _, expiration := range []string{"not-a-date", time.Now().Add(-time.Minute).Format(time.RFC3339)} {
		op := base
		op.Expiration = expiration
		if checkOperation(op) == nil {
			t.Fatal("accepted invalid expiration")
		}
	}
	op = base
	op.URL += "&Expires=1"
	if !errors.Is(checkOperation(op), expiredOperation) {
		t.Fatal("ignored URL-only expiration")
	}
	base.Expiration = time.Now().Add(time.Hour).Format(time.RFC3339)
	if err := checkOperation(base); err != nil {
		t.Fatal(err)
	}
}

func TestTransportErrorDisclosure(t *testing.T) {
	for _, secret := range []string{sampleLink, "Bearer eyJtest.more.token", "-----BEGIN PRIVATE KEY-----", "BAD_HASH\r\nPRIVATE_SENTINEL", strings.Repeat("A", 128)} {
		shown := explain([]issue{{Code: secret}, {Code: "ITMS-90001", Detail: secret, Description: secret, Title: secret}, {Code: "BAD_HASH"}, {Code: "ENTITY_ERROR.ATTRIBUTE.INVALID"}, {Code: "WARN1"}, {Code: "DROP"}})
		if shown != "ITMS-90001 · BAD_HASH · ENTITY_ERROR.ATTRIBUTE.INVALID · WARN1" {
			t.Fatal("unexpected or unsafe diagnostic text")
		}
	}
}

func TestTransportKeyInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "PRIVATE_SENTINEL.p8")
	cfg := Config{KeyPath: path, KeyID: "TEST123456", Individual: true, Issuer: "unused"}
	keyPEM := func(curve elliptic.Curve) []byte {
		key, e := ecdsa.GenerateKey(curve, rand.Reader)
		if e != nil {
			t.Fatal(e)
		}
		der, e := x509.MarshalPKCS8PrivateKey(key)
		if e != nil {
			t.Fatal(e)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	}
	good := keyPEM(elliptic.P256())
	for _, bad := range [][]byte{nil, []byte("PRIVATE_SENTINEL"), keyPEM(elliptic.P384()), append(good, good...), append([]byte("noise\n"), good...), make([]byte, 16385)} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := New(cfg); err == nil || strings.Contains(err.Error(), "PRIVATE_SENTINEL") {
			t.Fatal("accepted malformed key or echoed path")
		}
	}
	if err := os.WriteFile(path, good, 0600); err != nil {
		t.Fatal(err)
	}
	c, err := New(cfg)
	if err != nil || c.cfg.KeyPath != "" || c.cfg.Issuer != "" {
		t.Fatal("key read failed or unnecessary metadata retained")
	}
}

type cutOffBody struct{}

func (cutOffBody) Read([]byte) (int, error) { return 0, errors.New(sampleLink) }

func TestTransportInterruptedResponse(t *testing.T) {
	c, _ := fixture(t, false)
	n := 0
	c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		n++
		if r.Body != nil {
			defer r.Body.Close()
		}
		res := fakeResponse(r, 200, "")
		if r.Method == "GET" && n == 2 {
			return fakeResponse(r, 200, appReply), nil
		}
		res.Body = io.NopCloser(io.MultiReader(strings.NewReader(committed), cutOffBody{}))
		return res, nil
	})
	if _, err := c.Lookup(t.Context(), bundle); err != nil || n != 2 {
		t.Fatal("GET was not safely retried")
	}
	n = 0
	err := c.api(t.Context(), "PATCH", "buildUploadFiles/file-2", obj{}, &obj{})
	if !ambiguous(err) || n != 1 || strings.Contains(err.Error(), "PRIVATE_SENTINEL") {
		t.Fatal("lost PATCH response misclassified")
	}
}

func TestTransportCanceledWrite(t *testing.T) {
	c, _ := fixture(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		n++
		cancel()
		return nil, errors.New(sampleLink)
	})
	err := c.api(ctx, "POST", "buildUploads", obj{}, &obj{})
	if !ambiguous(err) || !errors.Is(err, context.Canceled) || n != 1 {
		t.Fatal("in-flight cancellation lost reservation ambiguity")
	}
	err = c.api(ctx, "POST", "buildUploads", obj{}, &obj{})
	if ambiguous(err) || !errors.Is(err, context.Canceled) || n != 1 {
		t.Fatal("pre-cancelled write reached transport")
	}
}

func TestTransportProgressTimeout(t *testing.T) {
	c, f := fixture(t, false)
	if err := f.Truncate(40); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
			defer r.Body.Close()
			for {
				select {
				case <-r.Context().Done():
					return nil, r.Context().Err()
				case <-time.After(time.Minute):
					if _, err := io.ReadFull(r.Body, make([]byte, 1)); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
		start := time.Now()
		again, e := c.put(t.Context(), f, operation{Method: "PUT", URL: sampleLink, Length: 40}, func(int64) {})
		if !again || e == nil || time.Since(start) != partTimeout {
			t.Fatalf("wrong hard limit %v", time.Since(start))
		}
	})
}

func TestTransportRejectsInvalidLookup(t *testing.T) {
	c, _ := fixture(t, false)
	for _, input := range []string{sampleLink, "-----BEGIN PRIVATE KEY-----", "eyJhbGciOiJFUzI1NiJ9.demo.demo", "Bearer eyJdemo.demo.demo", "a\r\nB"} {
		if _, err := c.Lookup(t.Context(), input); err == nil || strings.Contains(err.Error(), input) {
			t.Fatal("unsafe App lookup")
		}
	}
}
