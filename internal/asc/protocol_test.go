package asc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// No request leaves this process. Keys and file data are created for each test.
const (
	sampleIPA   = "PK\x03\x04\x00\xffabc\x00xyz"
	bundle      = "com.example.local"
	lookup      = "GET /v1/apps"
	create      = "POST /v1/buildUploads"
	register    = "POST /v1/buildUploadFiles"
	first       = "PUT /first?sig=private%2Bstorage"
	second      = "PUT /second?sig=private%2Bstorage"
	commit      = "PATCH /v1/buildUploadFiles/file-2"
	listPath    = "GET /v1/apps/123/buildUploads"
	statusPath  = "GET /v1/buildUploads/upload-1?include=build"
	appReply    = `{"data":[{"id":"123","attributes":{"name":"样例","bundleId":"com.example.local"}}]}`
	uploadReply = `{"data":{"id":"upload-1","attributes":{"state":{"state":"AWAITING_UPLOAD"}}}}`
	// Intentionally out of order. Each PUT must read the correct section even on retry.
	fileReply = `{"data":{"id":"file-2","attributes":{"uploadOperations":[
		{"method":"PUT","url":"https://storage.invalid/second?sig=private%2Bstorage","offset":5,"length":8,
		 "requestHeaders":[{"name":"Content-Length","value":"8"},{"name":"X-Part","value":"B"}]},
		{"method":"PUT","url":"https://storage.invalid/first?sig=private%2Bstorage","offset":0,"length":5,
		 "requestHeaders":[{"name":"Host","value":"storage.invalid"},{"name":"X-Part","value":"A"}]}
	]}}}`
	committed  = `{"data":{"id":"file-2","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`
	processing = `{"data":{"id":"upload-1","attributes":{"state":{"state":"PROCESSING"}}}}`
	complete   = `{"data":{"id":"upload-1","attributes":{"state":{"state":"COMPLETE","warnings":[{"code":"WARN1","description":"test warning"}]}}},"included":[{"type":"builds","attributes":{"processingState":"VALID"}}]}`
)

type responseStep struct {
	request string
	status  int // 0 simulates a transport error
	body    string
}

type mockTransport func(*http.Request) (*http.Response, error)

func (m mockTransport) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

func checkJWT(t *testing.T, cfg Config, key *ecdsa.PublicKey, auth string) {
	t.Helper()
	token, ok := strings.CutPrefix(auth, "Bearer ")
	parts := strings.Split(token, ".")
	if !ok || len(parts) != 3 {
		t.Fatal("missing Bearer JWT")
	}
	decode := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig := decode(parts[2])
	if len(sig) != 64 || !ecdsa.Verify(key, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("invalid ES256 signature")
	}
	var header struct{ Alg, Kid, Typ string }
	var claims struct {
		Aud, Iss, Sub string
		Iat, Exp      int64
	}
	if json.Unmarshal(decode(parts[0]), &header) != nil || header.Alg != "ES256" || header.Kid != cfg.KeyID || header.Typ != "JWT" {
		t.Fatal("wrong JWT header")
	}
	now := time.Now().Unix()
	if json.Unmarshal(decode(parts[1]), &claims) != nil || claims.Aud != "appstoreconnect-v1" || claims.Iat > now+5 || claims.Iat < now-60 || claims.Exp <= now || claims.Exp-claims.Iat > 1200 {
		t.Fatal("invalid JWT claims or lifetime")
	}
	if cfg.Individual {
		if claims.Sub != "user" || claims.Iss != "" {
			t.Fatal("invalid individual claims")
		}
	} else if claims.Iss != cfg.Issuer || claims.Sub != "" {
		t.Fatal("invalid team claims")
	}
}

func checkBody(t *testing.T, route string, body []byte) {
	t.Helper()
	var want string
	switch route {
	case create:
		want = `{"data":{"type":"buildUploads","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"123"}}}}}`
	case register:
		want = `{"data":{"type":"buildUploadFiles","attributes":{"assetType":"ASSET","uti":"com.apple.ipa","fileName":"本地 样例.ipa","fileSize":13},"relationships":{"buildUpload":{"data":{"type":"buildUploads","id":"upload-1"}}}}}`
	case commit:
		want = fmt.Sprintf(`{"data":{"id":"file-2","type":"buildUploadFiles","attributes":{"uploaded":true,"sourceFileChecksums":{"file":{"algorithm":"MD5","hash":"%x"}}}}}`, md5.Sum([]byte(sampleIPA)))
	default:
		t.Fatal("unexpected request body")
	}
	var gotJSON, wantJSON any
	if json.Unmarshal(body, &gotJSON) != nil || json.Unmarshal([]byte(want), &wantJSON) != nil || !reflect.DeepEqual(gotJSON, wantJSON) {
		t.Fatalf("incorrect JSON for %s: %s", route, body)
	}
}

func fixture(t *testing.T, individual bool, steps ...responseStep) (*Client, *os.File) {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{KeyID: "FOO1234567", Issuer: "11111111-2222-3333-4444-555555555555", KeyPath: filepath.Join(dir, "本地.p8"), Individual: individual}
	if individual {
		cfg.Issuer = ""
		cfg.KeyID = "FOO1234567AB"
	}
	if err = os.WriteFile(cfg.KeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "本地 样例.ipa"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if _, err = f.WriteString(sampleIPA); err != nil {
		t.Fatal(err)
	} // Leave cursor at EOF.
	c.poll, c.backoff = time.Millisecond, time.Millisecond
	n := 0
	t.Cleanup(func() {
		if n != len(steps) && !t.Failed() {
			t.Errorf("only %d/%d requests sent", n, len(steps))
		}
	})
	c.http.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			defer r.Body.Close()
			b, e := io.ReadAll(r.Body)
			if e != nil {
				t.Fatal(e)
			}
			body = b
		}
		route := r.Method + " " + r.URL.RequestURI()
		if r.URL.Path == "/v1/apps" {
			q := r.URL.Query()
			if q.Get("fields[apps]") != "name,bundleId" || q.Get("filter[bundleId]") != bundle || q.Get("limit") != "1" {
				t.Fatalf("unexpected query: %v", q)
			}
			route = r.Method + " " + r.URL.Path
		}
		if r.URL.Path == "/v1/apps/123/buildUploads" {
			q := r.URL.Query()
			if r.Method != "GET" || q.Get("filter[platform]") != "IOS" || q.Get("filter[cfBundleVersion]") != "42" || q.Get("filter[cfBundleShortVersionString]") != "1.2.3" {
				t.Fatal("unsafe filter")
			}
			route = listPath
			if n >= len(steps) || steps[n].request != route {
				if n >= len(steps) || steps[n].request != create {
					t.Fatal("unplanned reconciliation")
				}
				checkJWT(t, cfg, &key.PublicKey, r.Header.Get("Authorization"))
				return fakeResponse(r, 200, `{"data":[]}`), nil
			}
		}
		if n >= len(steps) || steps[n].request != route {
			t.Fatalf("unexpected request #%d: %s", n+1, route)
		}
		step := steps[n]
		n++
		if r.URL.Scheme != "https" {
			t.Fatal("non-HTTPS request")
		}
		if route == first || route == second {
			want, part := sampleIPA[:5], "A"
			if route == second {
				want, part = sampleIPA[5:], "B"
			}
			if r.URL.Host != "storage.invalid" || r.Host != "storage.invalid" || r.Header.Get("X-Part") != part || r.ContentLength != int64(len(want)) || string(body) != want {
				t.Fatalf("wrong storage target, headers or bytes for %s", route)
			}
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatal("credential sent to storage")
			}
		} else {
			if r.URL.Host != "api.appstoreconnect.apple.com" || r.Header.Get("Accept") != "application/json" {
				t.Fatal("wrong API host or headers")
			}
			checkJWT(t, cfg, &key.PublicKey, r.Header.Get("Authorization"))
			if r.Method != "GET" {
				if r.Header.Get("Content-Type") != "application/json" {
					t.Fatal("missing JSON Content-Type")
				}
				checkBody(t, route, body)
			}
		}
		if step.status == 0 {
			return nil, fmt.Errorf("simulated connection loss: %s %s", r.URL, r.Header.Get("Authorization"))
		}
		res := &http.Response{StatusCode: step.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(step.body)), Request: r}
		if step.status == 307 {
			res.Header.Set("Location", "https://example.invalid/redirect")
		}
		return res, nil
	})
	return c, f
}

func TestDeliveryProtocol(t *testing.T) {
	c, f := fixture(t, false,
		responseStep{lookup, 429, ""}, responseStep{lookup, 200, appReply},
		responseStep{create, 201, uploadReply}, responseStep{register, 201, fileReply},
		responseStep{first, 204, ""}, responseStep{second, 503, ""}, responseStep{second, 200, ""},
		responseStep{commit, 200, committed}, responseStep{statusPath, 200, processing},
		responseStep{statusPath, 200, strings.Replace(complete, "VALID", "PROCESSING", 1)},
		responseStep{statusPath, 200, complete})
	app, err := c.Lookup(t.Context(), bundle)
	if err != nil || app.ID != "123" || app.Attributes.Name != "样例" {
		t.Fatalf("lookup: %v, %v", app, err)
	}
	var phases []string
	var last Event
	err = c.Deliver(t.Context(), f, app, "1.2.3", "42", func(e Event) {
		if e.Bytes < 0 || e.Bytes > int64(len(sampleIPA)) {
			t.Errorf("invalid progress %d", e.Bytes)
		}
		if e.Phase != last.Phase {
			phases = append(phases, e.Phase)
		}
		last = e
	}, Options{Directory: t.TempDir(), Intent: "start"})
	if err != nil || strings.Join(phases, ",") != "hash,reconcile,reserve,send,commit,processing,done" || last.Bytes != 13 || !strings.Contains(last.Message, "WARN1") {
		t.Fatalf("delivery: %v, phases %v, final event %+v", err, phases, last)
	}
}

func TestIndividualLookup(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"found", 200, appReply, ""},
		{"not exact", 200, strings.Replace(appReply, bundle, bundle+".other", 1), bundle},
		{"redirect blocked", 307, "", "307"},
		{"auth rejected", 401, `{"errors":[{"code":"AUTH_TEST","detail":"denied"}]}`, "AUTH_TEST"},
		{"invalid JSON", 200, "{", "解析"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := fixture(t, true, responseStep{lookup, tc.status, tc.body})
			app, err := c.Lookup(t.Context(), bundle)
			if tc.want == "" {
				if err != nil || app.ID != "123" {
					t.Fatalf("lookup: %v %v", app, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestDeliveryErrors(t *testing.T) {
	start := []responseStep{{create, 201, uploadReply}, {register, 201, fileReply}}
	throughPut := []responseStep{start[0], start[1], {first, 200, ""}, {second, 200, ""}}
	throughCommit := append(throughPut, responseStep{commit, 200, committed})
	for _, tc := range []struct {
		name             string
		before, then     []responseStep
		errorText, phase string
	}{
		{"do not replay creation", nil, []responseStep{{create, 503, ""}, {listPath, 200, `{"data":[]}`}}, "", "pending"},
		{"do not replay lost POST", nil, []responseStep{{create, 0, ""}, {listPath, 200, `{"data":[]}`}}, "", "pending"},
		{"reject invalid ID", nil, []responseStep{{create, 201, `{"data":{"id":"../bad"}}`}, {listPath, 200, `{"data":[]}`}}, "", "pending"},
		{"permanent PUT rejection", start, []responseStep{{first, 403, "private%2Bstorage"}}, "403", ""},
		{"lost PUT retry limit", start, []responseStep{{first, 0, ""}, {first, 0, ""}, {first, 0, ""}, {first, 0, ""}}, "any", ""},
		{"file checksum failure", throughPut, []responseStep{{commit, 200, `{"data":{"id":"file-2","attributes":{"assetDeliveryState":{"state":"FAILED","errors":[{"code":"BAD_HASH"}]}}}}`}}, "BAD_HASH", ""},
		{"recover lost PATCH", throughPut, []responseStep{{commit, 0, ""}, {statusPath, 200, processing}, {statusPath, 200, complete}}, "", "done"},
		{"unconfirmed PATCH", throughPut, []responseStep{{commit, 0, ""}, {statusPath, 200, uploadReply}}, "", "pending"},
		{"unknown processing state", throughCommit, []responseStep{{statusPath, 200, strings.Replace(complete, "VALID", "OTHER", 1)}}, "", "pending"},
		{"invalid build", throughCommit, []responseStep{{statusPath, 200, strings.Replace(complete, "VALID", "INVALID", 1)}}, "", "failed"},
		{"failed upload", throughCommit, []responseStep{{statusPath, 200, `{"data":{"id":"upload-1","attributes":{"state":{"state":"FAILED","errors":[{"code":"BAD_BUILD"}]}}}}`}}, "", "failed"},
		{"unknown upload state", throughCommit, []responseStep{{statusPath, 200, `{"data":{"id":"upload-1","attributes":{"state":{"state":"UNKNOWN"}}}}`}}, "", "pending"},
		{"polling unavailable", throughCommit, []responseStep{{statusPath, 503, ""}, {statusPath, 503, ""}, {statusPath, 503, ""}}, "", "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := append(append([]responseStep{}, tc.before...), tc.then...)
			c, f := fixture(t, false, steps...)
			var last Event
			checkLeak := func(s string) {
				if strings.Contains(s, "Bearer ") || strings.Contains(s, "private%2Bstorage") || strings.Contains(s, "eyJ") {
					t.Error("transport credentials leaked")
				}
			}
			err := c.Deliver(t.Context(), f, App{ID: "123"}, "1.2.3", "42", func(e Event) {
				last = e
				checkLeak(e.Message)
			}, Options{Directory: t.TempDir(), Intent: "start"})
			if err != nil {
				checkLeak(err.Error())
			}
			if tc.errorText != "" {
				if err == nil || (tc.errorText != "any" && !strings.Contains(err.Error(), tc.errorText)) || last.Phase == "done" {
					t.Fatalf("expected rejection %q, got %v / %s", tc.errorText, err, last.Phase)
				}
			} else if err != nil || last.Phase != tc.phase {
				t.Fatalf("got %v / %s, want %s", err, last.Phase, tc.phase)
			}
		})
	}
}

func TestRejectBadOperations(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"overlap", `"offset":5`, `"offset":4`},
		{"gap", `"offset":5`, `"offset":6`},
		{"short", `"length":8`, `"length":7`},
		{"overflow", `"length":8`, `"length":9223372036854775807`},
		{"wrong method", `"PUT"`, `"POST"`},
		{"non TLS", "https://", "http://"},
		{"userinfo", "https://", "https://user@host.invalid@"},
		{"wrong host header", "\"value\":\"storage.invalid\"", "\"value\":\"other.invalid\""},
		{"cookie", `"Host"`, `"Cookie"`},
		{"wrong length", `"name":"Host","value":"storage.invalid"`, `"name":"Content-Length","value":"6"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := strings.Replace(fileReply, tc.from, tc.to, 1)
			if bad == fileReply {
				t.Fatal("test case did not change the response")
			}
			c, f := fixture(t, false, responseStep{create, 201, uploadReply}, responseStep{register, 201, bad})
			if err := c.Deliver(t.Context(), f, App{ID: "123"}, "1.2.3", "42", func(Event) {}, Options{Directory: t.TempDir(), Intent: "start"}); err == nil {
				t.Fatal("accepted invalid operation")
			}
		})
	}
}

func TestCancelDelivery(t *testing.T) {
	for _, phase := range []string{"hash", "send", "processing"} {
		t.Run(phase, func(t *testing.T) {
			var steps []responseStep
			if phase != "hash" {
				steps = append(steps, responseStep{create, 201, uploadReply}, responseStep{register, 201, fileReply}, responseStep{first, 200, ""})
			}
			if phase == "processing" {
				steps = append(steps, responseStep{second, 200, ""}, responseStep{commit, 200, committed}, responseStep{statusPath, 200, processing})
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c, f := fixture(t, false, steps...)
			count := 0
			err := c.Deliver(ctx, f, App{ID: "123"}, "1.2.3", "42", func(e Event) {
				if e.Phase == phase {
					count++
					if phase != "processing" || count == 2 {
						cancel()
					}
				}
			}, Options{Directory: t.TempDir(), Intent: "start"})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected cancellation, got %v", err)
			}
		})
	}
}

func fakeResponse(r *http.Request, code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}
}
