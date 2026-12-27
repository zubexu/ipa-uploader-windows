package asc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	partTimeout = 30 * time.Minute
	partIdle    = 90 * time.Second
)

var (
	dnsLabel         = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	dnsSuffix        = regexp.MustCompile(`^[a-z]{2,63}$`)
	headerName       = regexp.MustCompile(`^[A-Za-z0-9-]{1,128}$`)
	expiredOperation = errors.New("分片地址已过期。请接续原任务，重新获取上传地址。")
)

// The signed URL comes from the authenticated ASC response. Apple can use
// different storage providers. Require an HTTPS DNS name on the default port,
// without local names, IP literals, embedded credentials or URL fragments.
func storageHost(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Opaque != "" || u.Host == "" {
		return false
	}
	name := u.Hostname()
	if len(name) > 253 || (u.Host != name && u.Host != name+":443") {
		return false
	}
	name = strings.ToLower(name)
	labels := strings.Split(name, ".")
	if len(labels) < 2 || !dnsSuffix.MatchString(labels[len(labels)-1]) {
		return false
	}
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	for _, suffix := range []string{".localhost", ".local", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(name, suffix) {
			return false
		}
	}
	return name != "home.arpa"
}

// Validate all operations before sending a byte and check again on every retry.
// Do not expose the URL or header values, even in parsing errors.
func checkOperation(o operation) error {
	invalid := errors.New("苹果返回了无效的分片地址或上传指令。请核对任务后重试。")
	if o.Method != http.MethodPut || o.Offset < 0 || o.Length <= 0 || len(o.URL) > 32768 || strings.ContainsAny(o.URL, "#\\") {
		return invalid
	}
	u, e := url.Parse(o.URL)
	if e != nil || !storageHost(u) {
		return invalid
	}
	if o.Expiration != "" {
		when, e := time.Parse(time.RFC3339, o.Expiration)
		if e != nil {
			when, e = time.Parse("2006-01-02T15:04:05-0700", o.Expiration)
		}
		if e != nil {
			return invalid
		}
		if !when.After(time.Now()) {
			return expiredOperation
		}
	} else if stamp := u.Query().Get("Expires"); stamp != "" {
		// Older signed operations can carry an absolute Unix expiry only
		// in the URL. Do not mistake relative X-Amz-Expires for it.
		if unix, err := strconv.ParseInt(stamp, 10, 64); err == nil && unix <= time.Now().Unix() {
			return expiredOperation
		}
	}
	if len(o.RequestHeaders) > 64 {
		return invalid
	}
	seen := make(map[string]bool, len(o.RequestHeaders))
	for _, h := range o.RequestHeaders {
		if !headerName.MatchString(h.Name) || len(h.Value) > 8192 {
			return invalid
		}
		for i := range len(h.Value) {
			if h.Value[i] < 32 || h.Value[i] == 127 {
				return invalid
			}
		}
		name := strings.ToLower(h.Name)
		if seen[name] || strings.HasPrefix(name, "proxy-") || strings.HasPrefix(name, "x-forwarded-") {
			return invalid
		}
		seen[name] = true
		switch name {
		case "content-length":
			if h.Value != strconv.FormatInt(o.Length, 10) {
				return errors.New("分片大小与请求头不一致。")
			}
		case "host":
			if !strings.EqualFold(u.Host, h.Value) {
				return errors.New("分片目标与请求头不一致。")
			}
		case "authorization", "cookie", "cookie2", "set-cookie", "transfer-encoding", "connection", "keep-alive", "te", "trailer", "upgrade", "expect", "origin", "referer", "forwarded":
			return errors.New("苹果返回了不支持的上传请求头。")
		}
	}
	return nil
}

// net/http may return before finishing an asynchronous request-body read.
// Serialize Close with Read so no late progress event from an abandoned attempt
// can overwrite the next attempt or the final state.
type partBody struct {
	mu       sync.Mutex
	stream   *meter
	closed   bool
	watchdog *time.Timer
}

func (b *partBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, io.ErrClosedPipe
	}
	n, e := b.stream.Read(p)
	if n > 0 {
		b.watchdog.Reset(partIdle)
	}
	return n, e
}
func (b *partBody) Close() error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	return nil
}

func (c *Client) put(ctx context.Context, f *os.File, o operation, tell func(int64)) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if e := checkOperation(o); e != nil {
		return false, e
	}
	attempt, cancel := context.WithTimeout(ctx, partTimeout)
	defer cancel()
	body := &partBody{
		stream:   &meter{Reader: io.NewSectionReader(f, o.Offset, o.Length), tell: tell},
		watchdog: time.AfterFunc(partIdle, cancel),
	}
	defer body.watchdog.Stop()
	req, e := http.NewRequestWithContext(attempt, http.MethodPut, o.URL, body)
	if e != nil {
		return false, errors.New("无法创建分片请求。")
	}
	req.ContentLength = o.Length
	for _, h := range o.RequestHeaders {
		switch strings.ToLower(h.Name) {
		case "content-length", "host": // Validated above. net/http sends these directly.
		default:
			req.Header.Add(h.Name, h.Value)
		}
	}
	res, e := c.http.Do(req)
	_ = body.Close()
	if e != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if attempt.Err() != nil {
			return true, errors.New("分片传输超时，请检查网络连接或代理设置。")
		}
		return true, errors.New("传输中断，请检查网络或代理。")
	}
	// Only the status and Retry-After header matter. Never read a possibly
	// unbounded storage error body, or copy it into the UI.
	res.Body.Close()
	status := res.StatusCode
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if status == http.StatusOK || status == http.StatusCreated || status == http.StatusNoContent {
		if body.stream.pos != o.Length {
			return false, errors.New("分片未完整发送，已停止提交。请检查 IPA 文件后接续。")
		}
		return false, nil
	}
	if temporary(status) {
		delay := retryAfter(res.Header.Get("Retry-After"), time.Now())
		retry := delay <= maxRetryWait
		if retry && delay > 0 {
			if err := sleep(ctx, delay); err != nil {
				return false, err
			}
		}
		return retry, fmt.Errorf("分片服务暂时不可用或请求受限（HTTP %d）。请稍后接续原任务。", status)
	}
	if status == 401 || status == 403 || status == 410 {
		return false, fmt.Errorf("分片地址可能已过期或无权访问（HTTP %d）。请接续原任务，重新获取上传地址。", status)
	}
	return false, fmt.Errorf("分片上传失败（HTTP %d）。请核对原任务和网络设置。", status)
}
