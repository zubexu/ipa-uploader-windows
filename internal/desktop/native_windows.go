package desktop

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// Load the GUI libraries from the system directory even when the executable
// is launched from a folder containing other downloaded files.
func systemDirectory() string {
	getDir := kernel32.NewProc("GetSystemDirectoryW")
	buf := make([]uint16, 32768)
	n, _, err := getDir.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || n >= uintptr(len(buf)) {
		panic(fmt.Sprintf("无法获取 Windows 系统目录：%v", err))
	}
	return syscall.UTF16ToString(buf[:n]) + `\`
}

var (
	systemDir = systemDirectory()
	user32    = syscall.NewLazyDLL(systemDir + "user32.dll")
	ole32     = syscall.NewLazyDLL(systemDir + "ole32.dll")
	comdlg32  = syscall.NewLazyDLL(systemDir + "comdlg32.dll")

	getParent           = user32.NewProc("GetParent")
	setWindowPos        = user32.NewProc("SetWindowPos")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
	messageBox          = user32.NewProc("MessageBoxW")
	coInitialize        = ole32.NewProc("CoInitializeEx")
	coUninitialize      = ole32.NewProc("CoUninitialize")
	getOpenFileName     = comdlg32.NewProc("GetOpenFileNameW")
	dialogError         = comdlg32.NewProc("CommDlgExtendedError")
	shellExecute        = syscall.NewLazyDLL(systemDir + "shell32.dll").NewProc("ShellExecuteW")
	fileHook            = syscall.NewCallback(raiseDialog)
)

// The caller keeps its OS thread locked until CoUninitialize returns.
func initSTA() error {
	const apartmentThreaded, disableOLE1DDE = 0x2, 0x4
	hr, _, _ := coInitialize.Call(0, apartmentThreaded|disableOLE1DDE)
	if int32(hr) < 0 {
		return fmt.Errorf("初始化 Windows 桌面组件失败（0x%08X）", uint32(hr))
	}
	return nil
}

func openBrowser(url string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := initSTA(); err != nil {
		return err
	}
	defer coUninitialize.Call()
	verb, _ := syscall.UTF16PtrFromString("open")
	page, err := syscall.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	result, _, _ := shellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(page)), 0, 0, 1)
	if int(result) <= 32 {
		return fmt.Errorf("无法启动默认浏览器（Windows 错误码 %d）", int(result))
	}
	return nil
}

// OPENFILENAMEW, including the fields reserved by the Windows SDK.
type openFileName struct {
	size                         uint32
	owner, instance              uintptr
	filter, customFilter         *uint16
	maxCustomFilter, filterIndex uint32
	file                         *uint16
	maxFile                      uint32
	fileTitle                    *uint16
	maxFileTitle                 uint32
	initialDir, title            *uint16
	flags                        uint32
	fileOffset, fileExtension    uint16
	defaultExt                   *uint16
	customData, hook             uintptr
	templateName                 *uint16
	reserved                     uintptr
	reservedSize, flagsEx        uint32
}

// Match the 64-bit Windows SDK ABI on both amd64 and arm64. These are
// compile-time assertions, so they also cover builds on a non-Windows host.
var (
	_ [152]byte = [unsafe.Sizeof(openFileName{})]byte{}
	_ [48]byte  = [unsafe.Offsetof(openFileName{}.file)]byte{}
	_ [96]byte  = [unsafe.Offsetof(openFileName{}.flags)]byte{}
	_ [120]byte = [unsafe.Offsetof(openFileName{}.hook)]byte{}
)

func raiseDialog(child, msg, _, _ uintptr) uintptr {
	const wmInitDialog = 0x0110
	if msg == wmInitDialog {
		// Explorer-style hooks receive the child window, not the dialog.
		if dialog, _, _ := getParent.Call(child); dialog != 0 {
			const noSize, noMove = 1, 2
			setWindowPos.Call(dialog, ^uintptr(0), 0, 0, 0, 0, noSize|noMove) // HWND_TOPMOST
			setForegroundWindow.Call(dialog)
		}
	}
	return 0
}

func pickFile(title, ext string) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := initSTA(); err != nil {
		return "", err
	}
	defer coUninitialize.Call()

	const (
		hideReadOnly    = 0x4
		noChangeDir     = 0x8
		enableHook      = 0x20
		fileMustExist   = 0x1000
		noNetworkButton = 0x20000
		explorer        = 0x80000
		noFollowLinks   = 0x100000
		enableSizing    = 0x800000
		dontAddToRecent = 0x2000000
	)
	pattern := "*." + ext
	filter := utf16.Encode([]rune(title + " (" + pattern + ")\x00" + pattern + "\x00\x00"))
	caption, _ := syscall.UTF16PtrFromString(title)
	buf := make([]uint16, 32768)
	ofn := openFileName{
		size:   uint32(unsafe.Sizeof(openFileName{})),
		filter: &filter[0], filterIndex: 1,
		file: &buf[0], maxFile: uint32(len(buf)),
		title: caption, hook: fileHook,
		flags: hideReadOnly | noChangeDir | enableHook | fileMustExist | explorer |
			enableSizing | dontAddToRecent | noFollowLinks | noNetworkButton,
	}
	ok, _, _ := getOpenFileName.Call(uintptr(unsafe.Pointer(&ofn)))
	if ok == 0 {
		code, _, _ := dialogError.Call()
		if code == 0 {
			return "", nil
		}
		if code == 0x3003 { // FNERR_BUFFERTOOSMALL
			return "", fmt.Errorf("文件路径过长，请移到较短的本地路径后再试")
		}
		return "", fmt.Errorf("打开文件选择窗口失败（0x%X）", code)
	}
	return syscall.UTF16ToString(buf), nil
}

func showMessage(message string, options uintptr) uintptr {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const setForeground, topmost = 0x10000, 0x40000
	caption, _ := syscall.UTF16PtrFromString("IPA 上传工具")
	body, _ := syscall.UTF16PtrFromString(strings.ReplaceAll(message, "\x00", "�"))
	answer, _, _ := messageBox.Call(0, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(caption)), options|setForeground|topmost)
	return answer
}

func Alert(message string) {
	const iconError = 0x10
	showMessage(message, iconError)
}

func Confirm(message string) bool {
	const yesNo, iconWarning, defaultNo, idYes = 0x4, 0x30, 0x100, 6
	return showMessage(message, yesNo|iconWarning|defaultNo) == idYes
}
