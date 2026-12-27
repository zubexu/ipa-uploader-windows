// This opt-in integration test is never compiled into the uploader.
// It targets only the native file dialogs created by this test's OS thread.
package qa_windows

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"shipipa/internal/desktop"
)

type driver struct {
	thread                                                uintptr
	enum, getOwner, visible, getText, getItem, send, post *syscall.LazyProc
}

func newDriver(t *testing.T) driver {
	t.Helper()
	kernel := syscall.NewLazyDLL("kernel32.dll")
	thread, _, _ := kernel.NewProc("GetCurrentThreadId").Call()
	var dir [32768]uint16
	n, _, _ := kernel.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 || n >= uintptr(len(dir)) {
		t.Fatal("找不到 Windows 系统目录")
	}
	user := syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:n]), "user32.dll"))
	return driver{
		thread:   thread,
		enum:     user.NewProc("EnumThreadWindows"),
		getOwner: user.NewProc("GetWindowThreadProcessId"),
		visible:  user.NewProc("IsWindowVisible"),
		getText:  user.NewProc("GetWindowTextW"),
		getItem:  user.NewProc("GetDlgItem"),
		send:     user.NewProc("SendMessageW"),
		post:     user.NewProc("PostMessageW"),
	}
}

func (d driver) owns(hwnd uintptr) bool {
	var pid uint32
	tid, _, _ := d.getOwner.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return tid == d.thread && pid == uint32(os.Getpid())
}

func (d driver) text(hwnd uintptr) string {
	var buf [1024]uint16
	d.getText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:])
}

func (d driver) drive(title, path string, stop <-chan struct{}) error {
	// Only enumerate top-level windows of the OS thread pinned by the test.
	// Do not synthesize keyboard/mouse events or use the system clipboard.
	var dialog uintptr
	find := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		shown, _, _ := d.visible.Call(hwnd)
		if shown != 0 && d.owns(hwnd) && d.text(hwnd) == title {
			dialog = hwnd
			return 0
		}
		return 1
	})
	for dialog == 0 {
		select {
		case <-stop:
			return errors.New("原生选择窗口在自动操作前关闭")
		case <-time.After(80 * time.Millisecond):
			d.enum.Call(d.thread, find, 0)
		}
	}
	const (
		idOK              = 1
		idCancel          = 2
		wmCommand         = 0x111
		cdmSetControlText = 0x400 + 100 + 4
		edt1              = 0x480
		cmb13             = 0x47c
	)
	action := func(id uintptr) error {
		if !d.owns(dialog) || d.text(dialog) != title {
			return errors.New("测试窗口已变化，已停止操作")
		}
		ok, _, _ := d.post.Call(dialog, wmCommand, id, 0)
		if ok == 0 {
			return errors.New("无法操作本测试的选择窗口")
		}
		return nil
	}
	if path == "" {
		return action(idCancel)
	}
	value, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		_ = action(idCancel)
		return err
	}
	// Read back the exact synthetic path before allowing the dialog to open it.
	for _, id := range []uintptr{edt1, cmb13} {
		control, _, _ := d.getItem.Call(dialog, id)
		if control == 0 || !d.owns(control) {
			continue
		}
		d.send.Call(dialog, cdmSetControlText, id, uintptr(unsafe.Pointer(value)))
		if d.text(control) == path {
			return action(idOK)
		}
	}
	_ = action(idCancel)
	return errors.New("原生窗口未接受合成路径，已取消，未打开文件")
}

func TestNativePicker(t *testing.T) {
	if os.Getenv("SHIPIPA_NATIVE_QA") != "1" {
		t.Skip("仅在交互式 Windows 测试桌面显式启用")
	}
	root := filepath.Join(t.TempDir(), "仅用于自动化 合成样本")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ kind, title string }{
		{"ipa", "选择 IPA 安装包"},
		{"p8", "选择 App Store Connect API 私钥"},
	} {
		for _, verb := range []string{"select", "cancel"} {
			t.Run(tc.kind+"-"+verb, func(t *testing.T) {
				path := ""
				if verb == "select" {
					path = filepath.Join(root, "临时 样本."+tc.kind)
					// These bytes cannot represent a valid archive or private key.
					if err := os.WriteFile(path, []byte("SYNTHETIC UI FIXTURE"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				d := newDriver(t)
				stop := make(chan struct{})
				done := make(chan error, 1)
				go func() { done <- d.drive(tc.title, path, stop) }()
				got, err := desktop.Pick(tc.kind)
				close(stop)
				if automationErr := <-done; automationErr != nil {
					t.Fatal(automationErr)
				}
				if err != nil {
					t.Fatal(err)
				}
				if got == "" && path == "" {
					return
				}
				if got == "" || path == "" || !strings.EqualFold(filepath.Base(got), filepath.Base(path)) {
					t.Fatal("原生选择结果与测试操作不一致")
				}
				if !strings.EqualFold(got, path) {
					// A short 8.3 TEMP alias may expand in the common dialog.
					long, err := filepath.EvalSymlinks(path)
					if err != nil || !strings.EqualFold(got, long) {
						t.Fatalf("%s 选择结果并非合成样本", tc.kind)
					}
				}
			})
		}
	}
}
