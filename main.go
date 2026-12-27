// IPA Uploader. The browser is only a local UI. Keys, archives and all Apple
// network operations stay in this process; the browser never reads the key.
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"shipipa/internal/asc"
	"shipipa/internal/desktop"
	"shipipa/internal/ipa"
)

//go:embed web/*
var ui embed.FS

type obj = map[string]any
type task struct {
	Job string `json:"job"`
	asc.Event
	Active  bool   `json:"active"`
	Total   int64  `json:"total"`
	AppID   string `json:"appId"`
	AppName string `json:"appName"`
	IPA     string `json:"ipa"`
	Bundle  string `json:"bundle"`
	Version string `json:"version"`
	Build   string `json:"build"`
}
type service struct {
	host, secret, initial, storage string
	session                        asc.Config
	jobs                           map[string]bool
	starting, closing              bool

	mu      sync.Mutex
	last    atomic.Int64
	picker  atomic.Bool
	current task
	cancel  context.CancelFunc
	exit    chan struct{}
}
type input struct {
	Job            string     `json:"job"`
	Intent         string     `json:"intent"`
	ExpectedUpload string     `json:"expectedUpload"`
	AcceptWarnings bool       `json:"acceptWarnings"`
	Config         asc.Config `json:"config"`
	Path           string     `json:"path"`
	Kind           string     `json:"kind"`
	Bundle         string     `json:"bundle"`
	Version        string     `json:"version"`
	Build          string     `json:"build"`
}

func (s *service) data() task         { s.mu.Lock(); defer s.mu.Unlock(); return s.current }
func (s *service) touch()             { s.last.Store(time.Now().Unix()) }
func clean(path string) string        { return strings.Trim(strings.TrimSpace(path), "\"") }
func validPath(path, ext string) bool { return desktop.LocalFile(path, ext) }
func inspect(path string) (file *os.File, meta ipa.Info, err error) {
	if !validPath(path, ".ipa") {
		return nil, meta, errors.New("请选择本机的 .ipa 文件或填写完整路径。")
	}
	f, e := desktop.OpenLocal(path, ".ipa")
	if e != nil {
		return nil, meta, errors.New("无法打开 IPA，请确认文件存在且可读取。")
	}
	defer func() {
		if recover() != nil {
			f.Close()
			file = nil
			err = errors.New("IPA 格式异常，无法安全解析。")
		}
	}()
	i, e := ipa.Inspect(f)
	if e != nil {
		f.Close()
		return nil, meta, e
	}
	return f, i, nil
}
func credentials(cfg asc.Config) (*asc.Client, error) {
	cfg.KeyID = strings.TrimSpace(cfg.KeyID)
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	cfg.KeyPath = clean(cfg.KeyPath)
	if !validPath(cfg.KeyPath, ".p8") {
		return nil, errors.New("请选择本机上的 App Store Connect API 密钥（.p8）。")
	}
	return asc.New(cfg)
}

var validJob = regexp.MustCompile("^[a-f0-9]{32}$")

func (s *service) start(in input) error {
	if !validJob.MatchString(in.Job) || (in.Intent != "start" && in.Intent != "check" && in.Intent != "resume" && in.Intent != "adopt") {
		return errors.New("请求编号或操作无效，请刷新页面。")
	}
	s.mu.Lock()
	if s.current.Job == in.Job {
		s.mu.Unlock()
		return nil
	}
	if in.Intent == "adopt" && (s.current.Next != "adopt" || s.current.UploadID == "" || s.current.UploadID != in.ExpectedUpload || s.current.IPA != clean(in.Path) || s.current.Bundle != in.Bundle || s.current.Version != in.Version || s.current.Build != in.Build) {
		s.mu.Unlock()
		return errors.New("请先重新核对当前安装包与空任务，再确认接续。")
	}
	if s.closing || s.starting || s.current.Active || s.jobs[in.Job] {
		s.mu.Unlock()
		return errors.New("此操作已处理或另有任务运行中，请核对状态。")
	}
	s.starting = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.starting = false; s.mu.Unlock() }()
	path := clean(in.Path)
	f, i, e := inspect(path)
	if e != nil {
		return e
	}
	if len(i.Problems) > 0 {
		f.Close()
		return errors.New(strings.Join(i.Problems, " "))
	}
	if len(i.Warnings) > 0 && !in.AcceptWarnings && in.Intent != "check" {
		f.Close()
		return errors.New("请先核对预检警告。")
	}
	if i.BundleID != in.Bundle || i.Version != in.Version || i.Build != in.Build {
		f.Close()
		return errors.New("安装包信息已变化，请重新选择并检查。")
	}
	c, e := credentials(in.Config)
	if e != nil {
		f.Close()
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current.Active {
		f.Close()
		return errors.New("已有一个上传任务，请等待完成。")
	}
	if s.jobs == nil {
		s.jobs = map[string]bool{}
	}
	s.jobs[in.Job] = true
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.current = task{Job: in.Job, Event: asc.Event{Phase: "lookup", Message: "正在匹配 App Store Connect 中的 App"}, Active: true, Total: i.Size, IPA: path, Bundle: i.BundleID, Version: i.Version, Build: i.Build}
	go s.run(ctx, c, f, i, in.Intent, in.ExpectedUpload)
	return nil
}
func (s *service) run(ctx context.Context, c *asc.Client, f *os.File, i ipa.Info, intent, expectedUpload string) {
	var problem error
	defer f.Close()
	defer func() {
		if recover() != nil {
			problem = errors.New("上传遇到意外错误，请到 App Store Connect 核对记录。")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		v := &s.current
		switch {
		case v.Phase == "existing" || v.Phase == "done" || v.Phase == "pending" || v.Phase == "failed":
		case ctx.Err() != nil:
			v.Next = "check"
			if v.Phase == "processing" || v.Phase == "commit" || v.Phase == "reserve" || v.Phase == "reconcile" {
				v.Phase = "pending"
				v.Message = "已停止等待。请在 App Store Connect 确认上传结果。"
			} else {
				v.Phase = "cancelled"
				v.Message = "已停止本次操作。可核对已有任务和已确认分片。"
				if v.UploadID == "" && intent == "start" {
					v.Next = "start"
				}
			}
		case problem != nil:
			previous := v.Phase
			v.Phase = "failed"
			v.Message = problem.Error()
			v.Next = "start"
			if intent != "start" || v.UploadID != "" || previous == "commit" || previous == "reserve" {
				v.Next = "check"
			}
		}
		if v.Phase == "failed" || v.Phase == "cancelled" {
			v.Bytes = v.Confirmed
		}
		v.Active = false
		s.cancel()
		s.cancel = nil
		s.touch()
	}()
	a, e := c.Lookup(ctx, i.BundleID)
	if e != nil {
		problem = e
		return
	}
	s.mu.Lock()
	s.current.AppID = a.ID
	s.current.AppName = a.Attributes.Name
	s.mu.Unlock()
	problem = c.Deliver(ctx, f, a, i.Version, i.Build, func(v asc.Event) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if v.UploadID == "" && v.Phase == "hash" {
			v.UploadID = s.current.UploadID
		}
		s.current.Event = v
	}, asc.Options{Directory: s.storage, Intent: intent, ExpectedUpload: expectedUpload})
}

// A voluntary session cache holds identifiers and the path only. Version 1.1
// never reads or writes a previous release's settings.json.
func (s *service) saveConfig(cfg asc.Config) error {
	if _, err := credentials(cfg); err != nil {
		return err
	}
	if cfg.Individual {
		cfg.Issuer = ""
	}
	cfg.KeyID = strings.TrimSpace(cfg.KeyID)
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	cfg.KeyPath = clean(cfg.KeyPath)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session = cfg
	return nil
}
func (s *service) readConfig() (asc.Config, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session, s.session.KeyPath != ""
}
func (s *service) action(ctx context.Context, command string, in input) (any, error) {
	switch command {
	case "init":
		cfg, saved := s.readConfig()
		s.mu.Lock()
		v, path := s.current, s.initial
		s.mu.Unlock()
		if v.IPA != "" {
			path = v.IPA
		}
		return obj{"config": cfg, "saved": saved, "path": path, "task": v}, nil
	case "pick":
		if !s.picker.CompareAndSwap(false, true) {
			return nil, errors.New("请先关闭已打开的文件选择窗口。")
		}
		defer s.picker.Store(false)
		path, e := desktop.Pick(in.Kind)
		return obj{"path": path}, e
	case "inspect", "select":
		f, i, e := inspect(clean(in.Path))
		if command == "select" && e == nil {
			s.mu.Lock()
			if !s.current.Active && !s.starting {
				s.initial = clean(in.Path)
				s.current = task{}
			}
			s.mu.Unlock()
		}
		if f != nil {
			f.Close()
		}
		return i, e
	case "save":
		return obj{}, s.saveConfig(in.Config)
	case "forget":
		s.mu.Lock()
		s.session = asc.Config{}
		s.mu.Unlock()
		return obj{}, nil
	case "test":
		c, e := credentials(in.Config)
		if e != nil {
			return nil, e
		}
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		a, e := c.Lookup(ctx, in.Bundle)
		if e != nil {
			return nil, e
		}
		if a.ID == "" {
			return obj{"message": "API 认证成功。选择 IPA 后将自动匹配 App。"}, nil
		}
		return obj{"message": "已连接并匹配 " + a.Attributes.Name + "（" + a.ID + "）"}, nil
	case "start":
		if e := s.start(in); e != nil {
			return nil, e
		}
		return s.data(), nil
	case "status":
		return s.data(), nil
	case "cancel":
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.cancel != nil && in.Job != s.current.Job {
			return nil, errors.New("任务已变更，请刷新后再操作。")
		}
		if s.cancel != nil {
			s.cancel()
		}
		return obj{}, nil
	case "exit":
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.starting || s.current.Active {
			return nil, errors.New("请先取消任务或等待上传结束。")
		}
		select {
		case s.exit <- struct{}{}:
			s.closing = true
		default:
		}
		return obj{}, nil
	}
	return nil, errors.New("未知操作。")
}
func (s *service) handler() http.Handler {
	dir, _ := fs.Sub(ui, "web")
	static := http.FileServer(http.FS(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.Host != s.host {
			http.Error(w, "Forbidden", 403)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method != "GET" && r.Method != "HEAD" {
				http.Error(w, "Forbidden", 403)
				return
			}
			// Do not depend on Windows registry MIME associations for .js or .css.
			switch r.URL.Path {
			case "/":
				h.Set("Content-Type", "text/html; charset=utf-8")
			case "/app.js":
				h.Set("Content-Type", "text/javascript; charset=utf-8")
			case "/style.css":
				h.Set("Content-Type", "text/css; charset=utf-8")
			case "/icon.png":
				h.Set("Content-Type", "image/png")
			case "/licenses.txt":
				h.Set("Content-Type", "text/plain; charset=utf-8")
			default:
				http.NotFound(w, r)
				return
			}
			static.ServeHTTP(w, r)
			return
		}
		if r.Method != "POST" || r.Header.Get("Origin") != "http://"+s.host || r.Header.Get("Content-Type") != "application/json" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Session")), []byte(s.secret)) != 1 {
			http.Error(w, "Forbidden", 403)
			return
		}
		s.touch()
		h.Set("Content-Type", "application/json; charset=utf-8")
		var in input
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 96*1024)).Decode(&in) != nil {
			http.Error(w, "Bad request", 400)
			return
		}
		result, e := s.action(r.Context(), strings.TrimPrefix(r.URL.Path, "/api/"), in)
		if e != nil {
			result = obj{"error": e.Error()}
		}
		_ = json.NewEncoder(w).Encode(result)
	})
}
func launch(l net.Listener, initial, storage string, open func(string) error) error {
	var random [32]byte
	rand.Read(random[:])
	s := &service{host: l.Addr().String(), secret: base64.RawURLEncoding.EncodeToString(random[:]), initial: initial, storage: storage, exit: make(chan struct{}, 1)}
	s.touch()
	server := http.Server{ErrorLog: log.New(io.Discard, "", 0), Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	done := make(chan error, 1)
	go func() { done <- server.Serve(l) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()
	if err := open("http://" + s.host + "/#" + s.secret); err != nil {
		return err
	}
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			s.mu.Lock()
			expired := !s.current.Active && !s.starting && !s.picker.Load() && time.Now().Unix()-s.last.Load() > 240
			if expired {
				s.closing = true
			}
			s.mu.Unlock()
			if expired {
				return nil
			}
		case <-s.exit:
			return nil
		case e := <-done:
			return e
		}
	}
}
func main() {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		desktop.Alert("无法启动本机上传界面，请检查本机网络策略。")
		return
	}
	defer l.Close()
	initial := ""
	if len(os.Args) > 1 && strings.EqualFold(filepath.Ext(os.Args[1]), ".ipa") {
		initial, _ = filepath.Abs(os.Args[1])
	}
	storage := ""
	root := os.Getenv("LOCALAPPDATA")
	if root == "" {
		root, _ = os.UserConfigDir()
	}
	if filepath.IsAbs(root) {
		storage = filepath.Join(root, "IPAUploader", "receipts-v1")
	}
	if e := launch(l, initial, storage, desktop.Open); e != nil {
		desktop.Alert("无法打开本机上传界面，请检查默认浏览器设置并重新启动工具。")
	}
}
