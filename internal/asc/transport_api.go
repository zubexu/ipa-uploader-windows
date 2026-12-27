package asc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Never wrap a transport error. It may contain a request URL, headers or
// bytes from an upstream service. The only causes we retain are ctx.Err().
type apiFailure struct {
	message   string
	cause     error
	uncertain bool
	delay     time.Duration
}

func (e *apiFailure) Error() string { return e.message }
func (e *apiFailure) Unwrap() error { return e.cause }

// An ambiguous write may already have taken effect. Its caller must reconcile
// the reservation with ASC, even if the response is malformed or truncated.
func ambiguous(err error) bool {
	var e *apiFailure
	return errors.As(err, &e) && e.uncertain
}

const (
	maxRetryWait = 30 * time.Second
	apiDeadline  = 45 * time.Second
	maxResponse  = 32 << 20
	maxErrorBody = 64 << 10
)

// Accept delta-seconds and HTTP dates. Do not clamp a long server delay to a
// shorter value and send a request early. The caller stops automatic retries.
func retryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if strings.Trim(value, "0123456789") == "" {
		n, e := strconv.ParseUint(value, 10, 32)
		if e != nil || n > uint64(maxRetryWait/time.Second) {
			return maxRetryWait + time.Second
		}
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(value); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

func temporary(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500 && status <= 599
}

func stopped(err error) *apiFailure {
	if errors.Is(err, context.DeadlineExceeded) {
		return &apiFailure{message: "苹果接口请求超时，请检查网络与代理设置。", cause: context.DeadlineExceeded}
	}
	return &apiFailure{message: "已停止请求。", cause: context.Canceled}
}

func (c *Client) api(ctx context.Context, method, path string, payload obj, out any) error {
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return stopped(ctx.Err())
		}
		retry, e := c.call(ctx, method, path, payload, out)
		if !retry || method != http.MethodGet || attempt >= 2 {
			return e
		}
		delay := c.backoff << attempt
		var failure *apiFailure
		if errors.As(e, &failure) {
			delay = max(delay, failure.delay)
		}
		if delay > maxRetryWait {
			return e
		}
		if err := sleep(ctx, delay); err != nil {
			return stopped(err)
		}
	}
}

func (c *Client) call(parent context.Context, method, path string, payload obj, out any) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, apiDeadline)
	defer cancel()
	write := method == http.MethodPost || method == http.MethodPatch
	if (!write && method != http.MethodGet) || write != (payload != nil) {
		return false, errors.New("无效的 Apple API 请求。")
	}
	var body io.Reader
	if payload != nil {
		b, e := json.Marshal(payload)
		if e != nil {
			return false, errors.New("无法生成 Apple API 请求。")
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequestWithContext(ctx, method, "https://api.appstoreconnect.apple.com/v1/"+path, body)
	if e != nil {
		return false, errors.New("无法创建 Apple API 请求。")
	}
	tok, e := c.token()
	if e != nil {
		return false, e
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if write {
		req.Header.Set("Content-Type", "application/json")
		req.GetBody = nil // No transparent rewinding of a write, including on redirect.
	}
	if err := ctx.Err(); err != nil {
		return false, stopped(err)
	}
	lost := func(message string, retry bool) (bool, error) {
		failure := &apiFailure{message: message}
		if cause := ctx.Err(); cause != nil {
			failure = stopped(cause)
		}
		failure.uncertain = write
		return retry && parent.Err() == nil, failure
	}
	res, e := c.http.Do(req)
	if e != nil {
		return lost("无法连接 App Store Connect，请检查网络、代理和系统时间。", true)
	}
	defer res.Body.Close()
	status := res.StatusCode
	if status < 200 || status >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBody))
		delay := retryAfter(res.Header.Get("Retry-After"), time.Now())
		err := &apiFailure{
			message: apiError(status, b).Error(), delay: delay,
			uncertain: write && (status < 400 || status == http.StatusRequestTimeout || status >= 500),
		}
		return temporary(status) && delay <= maxRetryWait, err
	}
	expected := http.StatusOK
	if method == http.MethodPost {
		expected = http.StatusCreated
	}
	if status != expected {
		return lost("苹果返回了非预期的成功状态，请先核对上传记录。", false)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if e != nil {
		return lost("苹果接口响应中断，请检查网络连接。", true)
	}
	if len(b) > maxResponse {
		return lost("苹果接口响应过大，已停止解析。请核对上传记录。", false)
	}
	if write {
		var envelope struct{ Data struct{ ID, Type string } }
		if json.Unmarshal(b, &envelope) != nil || !idFormat.MatchString(envelope.Data.ID) {
			return lost("苹果未返回有效的任务或文件编号，请先核对上传记录。", false)
		}
		kind, id, _ := strings.Cut(path, "/")
		if (envelope.Data.Type != "" && envelope.Data.Type != kind) || (method == http.MethodPatch && envelope.Data.ID != id) {
			return lost("苹果返回的资源与请求不一致，请核对上传记录。", false)
		}
	}
	if out != nil && json.Unmarshal(b, out) != nil {
		return lost("苹果接口响应无法解析，请稍后再核对。", false)
	}
	return false, nil
}

func apiError(status int, b []byte) error {
	var res struct{ Errors []issue }
	if json.Unmarshal(b, &res) != nil {
		res.Errors = nil
	}
	summary := "苹果接口返回错误。请先核对上传记录。"
	switch status {
	case 400, 422:
		summary = "苹果未接受请求，请核对包标识、版本、构建号和 IPA 文件。"
	case 401:
		summary = "认证失败。请核对密钥类型、Key ID、Issuer ID、.p8 文件及系统时间。"
	case 403:
		summary = "没有权限。请检查密钥角色、App 访问范围和开发者协议状态。"
	case 404:
		summary = "资源不存在或当前密钥无权查看，请核对 App 和上传记录。"
	case 408:
		summary = "苹果接口请求超时，请稍后核对上传记录再重试。"
	case 409:
		summary = "构建版本或请求有冲突。请先核对已有记录，构建号已被成功使用时需要递增。"
	case 429:
		summary = "苹果限制了请求频率，请稍后重试。"
	default:
		if status >= 500 {
			summary = "苹果服务暂时不可用，请稍后核对上传记录再重试。"
		}
	}
	return fmt.Errorf("%s（HTTP %d）%s", summary, status, explain(res.Errors))
}
