package main

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/asn1"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"howett.net/plist"
	"shipipa/internal/asc"
)

// Tests use a generated fixture and a stateful, in-memory transport. This
// implementation cannot dial a TCP socket. No simulation code ships in the GUI.
func TestPreview(t *testing.T) {
	if os.Getenv("SHIPIPA_PREVIEW") != "1" {
		t.Skip("仅用于离线界面测试")
	}
	live := os.Getenv("SHIPIPA_READY")
	if !filepath.IsAbs(live) {
		t.Fatal("pass a new absolute SHIPIPA_READY file in an isolated temporary directory")
	}
	root := t.TempDir()
	path, cfg := makeFixture(t, root)
	invalid := filepath.Join(root, "错误安装包.ipa")
	if err := os.WriteFile(invalid, []byte("not an IPA"), 0600); err != nil {
		t.Fatal(err)
	}
	sim := &previewTransport{delay: 90 * time.Millisecond, created: os.Getenv("QA_EXISTING_EMPTY") == "1"}
	offline(t, sim)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	err = launch(listener, "", filepath.Join(root, "receipts"), func(url string) error {
		f, e := os.OpenFile(live, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		t.Cleanup(func() { _ = os.Remove(live) })
		defer f.Close()
		return json.NewEncoder(f).Encode(obj{"url": url, "ipa": path, "invalid": invalid, "keyPath": cfg.KeyPath, "keyId": cfg.KeyID, "issuer": cfg.Issuer})
	})
	if err != nil {
		t.Fatal(err)
	}
}
func makeFixture(t *testing.T, dir string) (string, asc.Config) {
	t.Helper()
	path := filepath.Join(dir, "星轨 · 合成包.ipa")
	previewArchive(t, path)
	f, i, err := inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if i.Profile != "App Store" || len(i.Problems)+len(i.Warnings) > 0 {
		t.Fatal("unexpected fixture status", i.Problems, i.Warnings)
	}
	cfg := asc.Config{KeyID: "QA12345678", Issuer: "11111111-2222-4333-8444-555555555555", KeyPath: filepath.Join(dir, "AuthKey_QA12345678.p8")}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(cfg.KeyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "ApiKey_QA12345678AB.p8"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), 0600); err != nil {
		t.Fatal(err)
	}
	return path, cfg
}
func offline(t *testing.T, rt *previewTransport) {
	t.Helper()
	old := http.DefaultTransport
	http.DefaultTransport = rt
	t.Cleanup(func() { http.DefaultTransport = old })
}

type previewTransport struct {
	mu                             sync.Mutex
	created, registered, committed bool
	total                          int64
	name                           string
	delay                          time.Duration
	calls                          []string
}

func (p *previewTransport) trace() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.calls, "\n")
}
func (p *previewTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.Body != nil {
		defer r.Body.Close()
	}
	const api = "api.appstoreconnect.apple.com/v1/"
	route := r.Method + " " + r.URL.Host + r.URL.Path
	p.calls = append(p.calls, route)
	code := 200
	var body any
	pstate := "AWAITING_UPLOAD"
	if p.committed {
		pstate = "COMPLETE"
	}
	up := obj{"id": "qa-upload", "type": "buildUploads", "attributes": obj{"platform": "IOS", "cfBundleShortVersionString": "1.2.3", "cfBundleVersion": "42", "state": obj{"state": pstate}}}
	file := func() obj {
		ops := []obj{}
		for i := range 2 {
			start, end := p.total*int64(i)/2, p.total*int64(i+1)/2
			ops = append(ops, obj{"method": "PUT", "url": fmt.Sprintf("https://storage.invalid/qa%d?sig=synthetic-secret", i), "length": end - start, "offset": start, "partNumber": i + 1})
		}
		return obj{"id": "qa-file", "type": "buildUploadFiles", "attributes": obj{"assetType": "ASSET", "uti": "com.apple.ipa", "fileName": p.name, "fileSize": p.total, "assetDeliveryState": obj{"state": pstate}, "uploadOperations": ops}}
	}
	switch route {
	case "GET " + api + "apps":
		body = obj{"data": []obj{{"id": "1234567890", "attributes": obj{"name": "星轨 · 模拟测试", "bundleId": "org.example.orbit"}}}}
	case "GET " + api + "apps/1234567890/buildUploads":
		list := []obj{}
		if p.created {
			list = append(list, up)
		}
		body = obj{"data": list}
	case "GET " + api + "buildUploads/qa-upload/buildUploadFiles":
		list := []obj{}
		if p.registered {
			list = append(list, file())
		}
		body = obj{"data": list}
	case "GET " + api + "buildUploadFiles/qa-file":
		body = obj{"data": file()}
	case "POST " + api + "buildUploads":
		if p.created {
			return nil, errors.New("duplicate upload")
		}
		code = 201
		p.created = true
		body = obj{"data": up}
	case "POST " + api + "buildUploadFiles":
		if p.registered {
			return nil, errors.New("duplicate file")
		}
		var md struct {
			Data struct {
				Attributes struct {
					FileSize int64
					FileName string
				}
			}
		}
		if e := json.NewDecoder(r.Body).Decode(&md); e != nil {
			return nil, e
		}
		code = 201
		p.total = md.Data.Attributes.FileSize
		p.name = md.Data.Attributes.FileName
		p.registered = true
		body = obj{"data": file()}
	case "PUT storage.invalid/qa0", "PUT storage.invalid/qa1":
		if r.Header.Get("Authorization") != "" {
			return nil, errors.New("credential transmitted")
		}
		for step := range int64(20) {
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-time.After(p.delay):
			}
			if _, err := io.CopyN(io.Discard, r.Body, r.ContentLength*(step+1)/20-r.ContentLength*step/20); err != nil {
				return nil, err
			}
		}
	case "PATCH " + api + "buildUploadFiles/qa-file":
		if p.committed {
			return nil, errors.New("duplicate confirmation")
		}
		p.committed = true
		pstate = "COMPLETE"
		body = obj{"data": file()}
	case "GET " + api + "buildUploads/qa-upload":
		body = obj{"data": up}
		if p.committed {
			body.(obj)["included"] = []obj{{"type": "builds", "attributes": obj{"processingState": "VALID"}}}
		}
	default:
		return nil, errors.New("offline preview blocked the request")
	}
	b, e := json.Marshal(body)
	if e != nil {
		return nil, e
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(b)), Header: make(http.Header), Request: r}, nil
}

// Unsigned structural fixture. No real application or Apple profile is used.
func previewArchive(t *testing.T, path string) {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	plistData := func(v obj) []byte { b, err := plist.Marshal(v, plist.XMLFormat); check(err); return b }
	info := plistData(obj{"CFBundleIdentifier": "org.example.orbit", "CFBundleDisplayName": "星轨 · 模拟测试", "CFBundleVersion": "42", "CFBundleShortVersionString": "1.2.3", "CFBundleExecutable": "Orbit", "CFBundleIcons": obj{"CFBundlePrimaryIcon": obj{"CFBundleIconFiles": []string{"AppIcon60x60"}}}})
	profile := plistData(obj{"ExpirationDate": time.Now().UTC().AddDate(1, 0, 0), "TeamIdentifier": []string{"TESTTEAM01"}, "Entitlements": obj{"application-identifier": "TESTTEAM01.org.example.orbit", "get-task-allow": false, "beta-reports-active": true}})
	type content struct {
		Type asn1.ObjectIdentifier
		Body []byte `asn1:"explicit,tag:0"`
	}
	type signed struct {
		Version int
		Digests []int `asn1:"set"`
		Content content
		Signers []int `asn1:"set"`
	}
	type envelope struct {
		Type asn1.ObjectIdentifier
		Body signed `asn1:"explicit,tag:0"`
	}
	cms, err := asn1.Marshal(envelope{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}, signed{1, nil, content{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}, profile}, nil}})
	check(err)
	exe := make([]byte, 112)
	for idx, n := range []uint32{0xfeedfacf, 0x0100000c, 0, 2, 1, 16, 0, 0, 0x1d, 16, 48, 64} {
		binary.LittleEndian.PutUint32(exe[idx*4:], n)
	}
	// Structural placeholder only. No certificate, private key or Apple signature.
	for idx, n := range []uint32{0xfade0cc0, 64, 1, 0, 20, 0xfade0c02, 44} {
		binary.BigEndian.PutUint32(exe[48+idx*4:], n)
	}

	file, err := os.Create(path)
	check(err)
	z := zip.NewWriter(file)
	icon := image.NewNRGBA(image.Rect(0, 0, 120, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			icon.SetNRGBA(x, y, color.NRGBA{30, 128, 210, 255})
		}
	}
	var iconPNG bytes.Buffer
	check(png.Encode(&iconPNG, icon))
	for name, data := range map[string][]byte{"AppIcon60x60@2x.png": iconPNG.Bytes(), "Info.plist": info, "embedded.mobileprovision": cms, "_CodeSignature/CodeResources": plistData(obj{"files2": obj{}}), "Orbit": exe, "sample.dat": make([]byte, 3<<20)} {
		entry, err := z.CreateHeader(&zip.FileHeader{Name: "Payload/Orbit.app/" + name, Method: zip.Store})
		check(err)
		_, err = entry.Write(data)
		check(err)
	}
	check(z.Close())
	check(file.Close())
}
