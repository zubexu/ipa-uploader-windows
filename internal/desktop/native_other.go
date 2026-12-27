//go:build !windows

package desktop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

func openBrowser(url string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("请手动打开本机上传页面")
	}
	return exec.Command("/usr/bin/open", url).Run()
}

func pickFile(title, ext string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("请手动填写文件路径")
	}
	const script = `on run argv
		try
			activate
			return POSIX path of (choose file with prompt (item 1 of argv) of type {item 2 of argv})
		on error number -128
			return ""
		end try
	end run`
	out, err := exec.Command("/usr/bin/osascript", "-e", script, title, ext).Output()
	if err != nil {
		return "", fmt.Errorf("文件选择失败，请手动填写路径（%w）", err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func Alert(message string) { fmt.Fprintln(os.Stderr, message) }
func Confirm(string) bool  { return false }

// The non-Windows implementation is for local fixtures and browser QA.
// In particular, macOS temp directories may have /var as a symlink.
func localFile(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(path, "//") {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}

func openFile(path string) (*os.File, error) { return os.Open(path) }

func RegularFile(f *os.File, st os.FileInfo) bool {
	return f != nil && st != nil && st.Mode().IsRegular()
}

func samePath(_ *os.File, st os.FileInfo, path string) bool {
	current, err := os.Lstat(path)
	return err == nil && os.SameFile(st, current)
}

var locks sync.Map

func lockTask(name string) (func(), error) {
	if _, loaded := locks.LoadOrStore(name, struct{}{}); loaded {
		return nil, errLocked
	}
	return func() { locks.Delete(name) }, nil
}
