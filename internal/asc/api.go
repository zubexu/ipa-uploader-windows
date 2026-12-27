// Package asc handles Apple's Build Uploads API. Only first-party API requests
// get an ES256 token. Signed storage requests use a separate code path.
package asc

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"shipipa/internal/desktop"
)

type Config struct {
	KeyID      string `json:"keyId"`
	Issuer     string `json:"issuer"`
	Individual bool   `json:"individual"`
	KeyPath    string `json:"keyPath"`
}
type Client struct {
	key     *ecdsa.PrivateKey
	cfg     Config
	http    *http.Client
	poll    time.Duration
	backoff time.Duration
}
type obj = map[string]any

var teamKeyFormat = regexp.MustCompile(`^[A-Za-z0-9]{10}$`)
var individualKeyFormat = regexp.MustCompile(`^[A-Za-z0-9]{10}([A-Za-z0-9]{2})?$`)
var issuerFormat = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var idFormat = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,200}$`)
var appID = regexp.MustCompile(`^[0-9]{1,32}$`)
var lookupBundle = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*$`)

func New(cfg Config) (*Client, error) {
	if cfg.Individual {
		if !individualKeyFormat.MatchString(cfg.KeyID) {
			return nil, errors.New("个人密钥 Key ID 应为 Apple 提供的 12 位（兼容 10 位）字母或数字。")
		}
	} else if !teamKeyFormat.MatchString(cfg.KeyID) {
		return nil, errors.New("团队密钥 Key ID 应为 10 位字母或数字。若使用 12 位个人密钥，请选择个人模式。")
	}
	if !cfg.Individual && !issuerFormat.MatchString(cfg.Issuer) {
		return nil, errors.New("团队密钥需要 36 位 Issuer ID，包含连字符。请勿填写 Team ID。")
	}
	if !strings.HasSuffix(strings.ToLower(cfg.KeyPath), ".p8") {
		return nil, errors.New("请选择 App Store Connect API 的 .p8 私钥文件。")
	}
	f, err := desktop.OpenLocal(cfg.KeyPath, ".p8")
	if err != nil {
		return nil, errors.New("无法读取 .p8 文件，请重新选择。")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !desktop.RegularFile(f, st) || st.Size() < 1 || st.Size() > 16384 {
		return nil, errors.New("请选择有效的 .p8 文件。")
	}
	buf, err := io.ReadAll(io.LimitReader(f, 16385))
	defer clear(buf)
	if err != nil || int64(len(buf)) != st.Size() || len(buf) > 16384 {
		return nil, errors.New(".p8 文件读取失败。")
	}
	block, rest := pem.Decode(buf)
	invalid := errors.New("无法解析密钥。需要 Apple 下载的 P-256 PKCS#8 私钥文件（.p8）。")
	if block == nil {
		return nil, invalid
	}
	defer clear(block.Bytes)
	if block.Type != "PRIVATE KEY" || len(block.Headers) != 0 || len(bytes.TrimSpace(rest)) != 0 ||
		!bytes.HasPrefix(bytes.TrimSpace(buf), []byte("-----BEGIN PRIVATE KEY-----")) || bytes.Count(buf, []byte("-----BEGIN ")) != 1 {
		return nil, invalid
	}
	v, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, invalid
	}
	k, ok := v.(*ecdsa.PrivateKey)
	if !ok || k.Curve != elliptic.P256() {
		return nil, invalid
	}
	cfg.KeyPath = ""
	if cfg.Individual {
		cfg.Issuer = ""
	}
	return &Client{
		key: k, cfg: cfg, http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		poll: 15 * time.Second, backoff: time.Second,
	}, nil
}
func enc(x obj) string { b, _ := json.Marshal(x); return base64.RawURLEncoding.EncodeToString(b) }
func (c *Client) token() (string, error) {
	now := time.Now().Unix()
	claims := obj{"aud": "appstoreconnect-v1", "iat": now - 10, "exp": now + 900}
	if c.cfg.Individual {
		claims["sub"] = "user"
	} else {
		claims["iss"] = c.cfg.Issuer
	}
	raw := enc(obj{"alg": "ES256", "kid": c.cfg.KeyID, "typ": "JWT"}) + "." + enc(claims)
	h := sha256.Sum256([]byte(raw))
	r, s, e := ecdsa.Sign(rand.Reader, c.key, h[:])
	if e != nil {
		return "", errors.New("API 令牌签名失败。")
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return raw + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

type issue struct{ Code, Description, Detail, Title string }
type state struct {
	State            string
	Errors, Warnings []issue
}

// Free-form Apple descriptions can echo identifiers, tokens or pre-signed URLs.
// Only short symbolic error codes are suitable for display in the local UI.
var issueCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]*([.-][A-Z0-9_]+)*$`)

func explain(issues []issue) string {
	var pieces []string
	for _, e := range issues {
		if len(e.Code) > 48 || !issueCode.MatchString(e.Code) {
			continue
		}
		pieces = append(pieces, e.Code)
		if len(pieces) == 4 {
			break
		}
	}
	if len(issues) > 0 && len(pieces) == 0 {
		return "请在 App Store Connect 查看详情。"
	}
	return strings.Join(pieces, " · ")
}
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type App struct {
	ID         string
	Attributes struct{ Name, BundleID string }
}

func (c *Client) Lookup(ctx context.Context, bundle string) (App, error) {
	var r struct{ Data []App }
	q := url.Values{"fields[apps]": {"name,bundleId"}, "limit": {"1"}}
	if bundle != "" {
		// The connection-test route can run before local IPA validation.
		if len(bundle) > 255 || !lookupBundle.MatchString(bundle) {
			return App{}, errors.New("App 包标识无效。请重新选择 IPA。")
		}
		if first, _, ok := strings.Cut(bundle, "."); ok && strings.HasPrefix(first, "eyJ") && strings.Count(bundle, ".") == 2 {
			header, _ := base64.RawURLEncoding.DecodeString(first)
			if json.Valid(header) {
				return App{}, errors.New("请通过选择 IPA 提供包标识，勿在此处填写令牌。")
			}
		}
		q.Set("filter[bundleId]", bundle)
	}
	if err := c.api(ctx, "GET", "apps?"+q.Encode(), nil, &r); err != nil {
		return App{}, err
	}
	if r.Data == nil {
		return App{}, errors.New("苹果返回的 App 列表缺失，请稍后重试。")
	}
	if bundle == "" {
		return App{}, nil
	}
	for _, a := range r.Data {
		if a.Attributes.BundleID == bundle && appID.MatchString(a.ID) {
			return a, nil
		}
	}
	return App{}, fmt.Errorf("当前密钥找不到 %s。请先在 App Store Connect 创建对应 App，或确认访问权限。", bundle)
}
